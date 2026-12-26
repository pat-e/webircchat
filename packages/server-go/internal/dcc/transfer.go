package dcc

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"syscall"
	"time"

	"webircchat/internal/models"
)

const (
	spliceChunk  = 8 << 20
	fastLowat    = 256 << 10 // SO_RCVLOWAT of a fast transfer
	bufferSize   = 2 << 20
	tick         = 200 * time.Millisecond // longest wait before data is acknowledged
	ackEvery     = 200 * time.Millisecond
	ackFastEvery = 50 * time.Millisecond // once ackFastBytes are unacknowledged
	ackFastBytes = 4 << 20
	reportEvery  = time.Second
	speedWindow  = 5 * time.Second // the displayed speed is the average over this
	stallAfter   = 3 * time.Second
	finalAckWait = time.Second
)

// A mover copies up to limit bytes from the socket to the file. It returns early
// at the read deadline, and every byte it counted is in the file. It returns
// io.EOF once the sender has finished.
type mover func(limit int64) (int64, error)

// spliced moves data inside the kernel. On Linux, os.File.ReadFrom unwraps the
// LimitedReader and calls splice(2) from the socket to a pipe to the file. The
// connection must stay a bare *net.TCPConn for that.
func spliced(file *os.File, conn *net.TCPConn) mover {
	watermark := rcvLowat{set: func(n int) error { return setRcvLowat(conn, n) }, current: 1}
	return func(limit int64) (int64, error) {
		watermark.before(limit)
		limit = min(limit, spliceChunk)
		n, err := io.Copy(file, io.LimitReader(conn, limit))
		watermark.fast = err == nil && n == spliceChunk
		if err == nil && n < limit {
			err = io.EOF
		}
		var path *fs.PathError
		if errors.As(err, &path) {
			err = path.Err // It names the file even if the socket failed.
		}
		return n, err
	}
}

// rcvLowat makes the kernel wake a fast transfer once per fastLowat bytes
// instead of once per packet, which saves CPU time. A transfer is fast if the
// last read filled a whole spliceChunk before the deadline, i.e. within one tick
// (40 MB/s). Otherwise every byte wakes the reader, as usual.
type rcvLowat struct {
	set     func(int) error
	current int
	fast    bool
}

// before runs ahead of each read, with the number of bytes left in the file.
// The end of the file must not wait for bytes that never come, so at least
// fastLowat bytes have to follow the next chunk.
func (l *rcvLowat) before(left int64) {
	want := 1
	if l.fast && left >= spliceChunk+fastLowat {
		want = fastLowat
	}
	// This is only an optimization, so a refusal is ignored and tried again.
	if want != l.current && l.set(want) == nil {
		l.current = want
	}
}

// buffered collects up to one buffer before writing. TLS needs it, and so does
// the speed limit, which has to stop reading at small steps.
func buffered(file *os.File, conn net.Conn, size int) mover {
	buf := make([]byte, size)
	return func(limit int64) (int64, error) {
		part := buf[:min(limit, int64(size))]
		n := 0
		var err error
		for n < len(part) && err == nil {
			var k int
			k, err = conn.Read(part[n:])
			n += k
		}
		if n > 0 {
			if k, werr := file.Write(part[:n]); werr != nil {
				return int64(k), werr
			}
		}
		return int64(n), err
	}
}

// acker writes intermediate ACKs from its own goroutine. Some bots never read
// them, so a full send buffer must not stop the download.
type acker struct {
	conn  net.Conn
	total *int64
	next  chan int64
	done  chan struct{}
	err   error
}

func newAcker(conn net.Conn, total *int64) *acker {
	a := &acker{conn: conn, total: total, next: make(chan int64, 1), done: make(chan struct{})}
	go func() {
		defer close(a.done)
		for n := range a.next {
			if a.err == nil {
				_, a.err = conn.Write(makeAck(total, n))
			}
		}
	}()
	return a
}

func (a *acker) send(received int64) bool {
	select {
	case a.next <- received:
		return true
	default:
		return false
	}
}

// finish sends the last ACK, which many bots wait for before they count the
// transfer as complete.
func (a *acker) finish(received int64) {
	a.conn.SetWriteDeadline(time.Now().Add(finalAckWait))
	close(a.next)
	<-a.done
	if a.err == nil {
		a.conn.Write(makeAck(a.total, received))
	}
	if c, ok := a.conn.(interface{ CloseWrite() error }); ok {
		c.CloseWrite()
	}
}

// abort unblocks a pending write by closing the connection.
func (a *acker) abort() {
	a.conn.Close()
	close(a.next)
	<-a.done
}

func (m *Manager) transfer(ctx context.Context, conn net.Conn, file *os.File, offset int64, r Request, idle time.Duration) (int64, error) {
	total, rate := r.Offer.TotalBytes, r.Settings.SpeedLimitKBps*1024
	size := bufferSize
	if rate > 0 {
		// Steps of a tenth of a second keep the speed even.
		size = int(min(bufferSize, max(16<<10, rate/10)))
	}
	var move mover
	tcp, plain := conn.(*net.TCPConn)
	zeroCopy := plain && rate == 0 && !m.noSplice.Load()
	if zeroCopy {
		move = spliced(file, tcp)
	} else {
		move = buffered(file, conn, size)
	}
	if m.Debug.Enabled() {
		method := "buffered"
		if zeroCopy {
			method = "splice"
		}
		m.Debug.Log("DCC", r.Offer.NetworkID, "receiving from %s via %s", r.Offer.Bot, method)
	}
	acks := newAcker(conn, total)
	written, err := receive(ctx, conn, move, offset, total, rate, idle, acks, r.Progress)
	if zeroCopy && errors.Is(err, syscall.EINVAL) {
		// The file system cannot take spliced data. Retries use the buffer.
		m.noSplice.Store(true)
	}
	if err != nil {
		acks.abort()
		return written, err
	}
	acks.finish(written)
	return written, nil
}

func receive(ctx context.Context, conn net.Conn, move mover, offset int64, total *int64, rate float64,
	idle time.Duration, acks *acker, progress func(func(*models.Transfer))) (int64, error) {
	start := time.Now()
	written, acked, reported := offset, offset, offset
	lastData, lastAck, lastReport := start, start, start
	stalled, ended := false, false
	speeds := newSpeedometer(start, offset)
	for !ended && (total == nil || written < *total) {
		limit := int64(math.MaxInt64)
		if total != nil {
			limit = *total - written
		}
		if err := conn.SetReadDeadline(time.Now().Add(min(tick, idle))); err != nil {
			return written, err
		}
		n, err := move(limit)
		written += n
		now := time.Now()
		if n > 0 {
			lastData = now
		}
		switch {
		case ctx.Err() != nil:
			return written, ctx.Err()
		case err == io.EOF:
			ended = true
		case err != nil && !errors.Is(err, os.ErrDeadlineExceeded):
			return written, err
		case now.Sub(lastData) >= idle:
			return written, errors.New("DCC idle timeout")
		}
		complete := total != nil && written == *total
		if !stalled && !ended && now.Sub(lastData) >= stallAfter {
			stalled = true
			progress(func(t *models.Transfer) {
				t.ReceivedBytes, t.SpeedBps, t.ETASeconds = written, 0, nil
				t.StatusMessage = "Stalled — waiting for data..."
			})
		}
		since := now.Sub(lastAck)
		if written != acked && !ended && !complete && (since >= ackEvery || written-acked >= ackFastBytes && since >= ackFastEvery) {
			lastAck = now
			if acks.send(written) {
				acked = written
			}
		}
		if written != reported && (stalled || complete || now.Sub(lastReport) >= reportEvery) {
			if stalled {
				// Neither the stall nor the speed before it says anything about
				// the speed now, so measure anew. It is unknown until the next report.
				speeds = newSpeedometer(now, written)
			}
			speed := speeds.add(now, written)
			if stalled && complete {
				speed = bps(written-offset, now.Sub(start)) // There is no next report.
			}
			var eta *float64
			if total != nil && speed > 0 {
				v := math.Ceil(float64(*total-written) / speed)
				eta = &v
			}
			resumed := stalled
			progress(func(t *models.Transfer) {
				t.ReceivedBytes, t.SpeedBps, t.ETASeconds = written, speed, eta
				if resumed {
					t.StatusMessage = "Receiving"
				}
			})
			stalled, lastReport, reported = false, now, written
		}
		if rate > 0 {
			ahead := float64(written-offset)/rate - now.Sub(start).Seconds()
			if err := sleep(ctx, time.Duration(ahead*float64(time.Second))); err != nil {
				return written, err
			}
			if ahead > 0 {
				lastData = time.Now() // The pause was ours.
			}
		}
	}
	if total == nil {
		return written, nil
	}
	if written < *total {
		return written, errors.New("Incomplete DCC transfer")
	}
	if *total > 0 && excess(conn) {
		return written, errors.New("DCC size exceeded")
	}
	return written, nil
}

// excess reports whether the sender has already sent more than it offered.
func excess(conn net.Conn) bool {
	if conn.SetReadDeadline(time.Now().Add(5*time.Millisecond)) != nil {
		return false
	}
	n, _ := conn.Read(make([]byte, 1))
	return n > 0
}

// A speedometer averages the speed over the last speedWindow, so that a short
// pause of the disk or the network does not make the speed and ETA jump.
type speedometer struct {
	samples []speedSample // The oldest is where the average starts.
}

type speedSample struct {
	at    time.Time
	bytes int64
}

func newSpeedometer(at time.Time, bytes int64) *speedometer {
	return &speedometer{samples: []speedSample{{at, bytes}}}
}

// add records the bytes received so far and returns the average speed. Until the
// window is full, it is the average since the start.
func (s *speedometer) add(now time.Time, bytes int64) float64 {
	s.samples = append(s.samples, speedSample{now, bytes})
	for len(s.samples) > 1 && now.Sub(s.samples[1].at) >= speedWindow {
		s.samples = s.samples[1:]
	}
	return bps(bytes-s.samples[0].bytes, now.Sub(s.samples[0].at))
}

func bps(n int64, d time.Duration) float64 {
	return math.Round(float64(n) / max(d.Seconds(), 0.001))
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
