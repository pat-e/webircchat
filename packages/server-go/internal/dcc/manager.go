package dcc

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"webircchat/internal/debuglog"
	"webircchat/internal/models"
)

type resumeKey struct {
	network, bot, filename string
	port                   int
	token                  string
	offset                 int64
}

// Manager receives files into IncompleteDir and moves them to DownloadDir.
type Manager struct {
	Debug                      *debuglog.Logger
	DownloadDir, IncompleteDir string

	lookupURL string
	noSplice  atomic.Bool
	closeFile func(*os.File) error // for tests

	mu       sync.Mutex
	resumes  map[resumeKey]chan struct{}
	paths    map[string]bool
	publicIP string
}

func New(downloadDir, incompleteDir string) *Manager {
	return &Manager{DownloadDir: downloadDir, IncompleteDir: incompleteDir, lookupURL: "https://api.ipify.org",
		resumes: map[resumeKey]chan struct{}{}, paths: map[string]bool{}, closeFile: (*os.File).Close}
}

// Request is one download. Send delivers a "DCC ..." line to the bot as a CTCP.
// Progress passes a change to apply to the transfer.
type Request struct {
	Offer    Offer
	Settings models.Settings
	// Keep leaves the finished file in IncompleteDir, for extraction.
	Keep     bool
	Send     func(line string) error
	Progress func(change func(*models.Transfer))
}

// Moving is the status message while a file is moved to DownloadDir, which can
// take minutes if that is on another device.
const Moving = "Moving to downloads…"

var ErrFileChanged = errors.New("Received file is missing or was changed")

type Result struct {
	Path  string
	Bytes int64
}

func key(o Offer, offset int64) resumeKey {
	return resumeKey{o.NetworkID, strings.ToLower(o.Bot), o.Filename, o.Port, o.Token, offset}
}

// Accept handles DCC ACCEPT, the bot's agreement to resume. Unexpected ones are
// ignored.
func (m *Manager) Accept(o Offer) {
	if o.TotalBytes == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key(o, *o.TotalBytes)
	if ch := m.resumes[k]; ch != nil {
		close(ch)
		delete(m.resumes, k)
	}
}

// claim reserves the partial file, because two transfers must not write to it.
func (m *Manager) claim(path string) (release func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.paths[path] {
		return nil, errors.New("Partial file in use")
	}
	m.paths[path] = true
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.paths, path)
	}, nil
}

// Receive downloads one file. It returns ctx.Err() if cancelled and keeps the
// partial file so that a later call can resume it.
func (m *Manager) Receive(ctx context.Context, r Request) (Result, error) {
	start := time.Now()
	result, err := m.receive(ctx, r)
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		if m.Debug.Enabled() {
			m.Debug.Log("DCC", r.Offer.NetworkID, "%s transfer error after %s: %v", r.Offer.Bot, time.Since(start), err)
		}
	} else {
		if m.Debug.Enabled() {
			m.Debug.Log("DCC", r.Offer.NetworkID, "%s transfer complete bytes=%d elapsed=%s", r.Offer.Bot, result.Bytes, time.Since(start))
		}
	}
	return result, err
}

func (m *Manager) receive(ctx context.Context, r Request) (Result, error) {
	o := r.Offer
	name, err := SanitizeFilename(o.Filename)
	if err != nil {
		return Result{}, err
	}
	source := filepath.Join(m.IncompleteDir, name)
	release, err := m.claim(source)
	if err != nil {
		return Result{}, err
	}
	defer release()
	mode := "active"
	switch {
	case o.Port == 0 && !r.Settings.PassiveDccEnabled:
		return Result{}, errors.New("Passive DCC disabled")
	case o.Port == 0 && o.SSL:
		return Result{}, errors.New("Passive SSL DCC (reverse SSEND) is not supported")
	case o.Port == 0:
		mode = "passive"
	case o.SSL:
		mode = "active_ssl"
	}
	for _, dir := range []string{m.DownloadDir, m.IncompleteDir} {
		if err = os.MkdirAll(dir, 0777); err != nil {
			return Result{}, err
		}
	}
	var offset int64
	info, err := os.Lstat(source)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return Result{}, errors.New("Invalid partial file")
	case err == nil && o.TotalBytes != nil && info.Size() < *o.TotalBytes:
		offset = info.Size()
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return Result{}, err
	}
	r.Progress(func(t *models.Transfer) {
		t.Filename, t.TotalBytes, t.ReceivedBytes = name, o.TotalBytes, offset
		t.IncompletePath, t.Mode, t.FileComplete = &source, &mode, false
	})
	if m.Debug.Enabled() {
		m.Debug.Log("DCC", o.NetworkID, "claimed %s from %s offset=%d", name, o.Bot, offset)
	}
	timeout := time.Duration(r.Settings.RequestTimeoutSec) * time.Second
	if offset > 0 {
		if err = m.resume(ctx, r, name, offset, timeout); err != nil {
			return Result{}, err
		}
	}
	dialTimeout := timeout
	if o.Port != 0 {
		dialTimeout = min(timeout, 20*time.Second)
		r.Progress(func(t *models.Transfer) { t.StatusMessage = fmt.Sprintf("Connecting to %s:%d…", o.IP, o.Port) })
	} else {
		r.Progress(func(t *models.Transfer) { t.StatusMessage = "Waiting for bot to connect (passive DCC)…" })
	}
	conn, err := m.connect(ctx, r, name, dialTimeout)
	if err != nil {
		return Result{}, err
	}
	defer conn.Close()
	// Closing the socket interrupts splice, reads and writes at once. Skip the TLS
	// goodbye, which can block.
	raw := conn
	if c, ok := conn.(*tls.Conn); ok {
		raw = c.NetConn()
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()

	// Never use O_APPEND here. splice(2) rejects it, so Go would silently copy
	// through user space. Seeking to the end has the same effect.
	flags := os.O_WRONLY | os.O_CREATE | syscall.O_NOFOLLOW
	if offset == 0 {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(source, flags, 0666)
	if err != nil {
		return Result{}, err
	}
	received, err := int64(0), error(nil)
	if end, seekErr := file.Seek(0, io.SeekEnd); seekErr != nil || end != offset {
		err = errors.Join(errors.New("Partial file changed during resume"), seekErr)
	} else {
		r.Progress(func(t *models.Transfer) { t.Status, t.StatusMessage = "downloading", "Receiving" })
		received, err = m.transfer(ctx, conn, file, offset, r, min(timeout, 30*time.Second))
	}
	if err = errors.Join(err, m.closeFile(file)); err != nil {
		return Result{}, err
	}
	if err = ctx.Err(); err != nil {
		return Result{}, err
	}
	// Without an announced size, a lost connection looks like the end of the file,
	// so do not vouch for such a file.
	return m.finish(ctx, r, source, received, o.TotalBytes != nil)
}

// finish moves a received file to DownloadDir, unless it is kept for extraction.
func (m *Manager) finish(ctx context.Context, r Request, source string, size int64, complete bool) (Result, error) {
	if r.Keep {
		return Result{source, size}, nil
	}
	r.Progress(func(t *models.Transfer) {
		t.Status, t.StatusMessage, t.FileComplete = "downloading", Moving, complete
		t.ReceivedBytes, t.SpeedBps = size, 0
	})
	path, err := FinishFile(ctx, source, m.DownloadDir, filepath.Base(source))
	if err != nil {
		return Result{}, fmt.Errorf("Cannot move to downloads: %w", err)
	}
	return Result{path, size}, nil
}

// Finish retries only the last step of a download whose Transfer.FileComplete is
// set. It returns ErrFileChanged if the file has to be downloaded again.
func (m *Manager) Finish(ctx context.Context, r Request, source string, size int64) (Result, error) {
	release, err := m.claim(source)
	if err != nil {
		return Result{}, err
	}
	defer release()
	info, err := os.Lstat(source)
	if errors.Is(err, fs.ErrNotExist) || err == nil && (!info.Mode().IsRegular() || info.Size() != size) {
		return Result{}, ErrFileChanged
	}
	if err != nil {
		return Result{}, err
	}
	if err = os.MkdirAll(m.DownloadDir, 0777); err != nil {
		return Result{}, fmt.Errorf("Cannot move to downloads: %w", err)
	}
	result, err := m.finish(ctx, r, source, size, true)
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return result, err
}

// resume asks the bot to continue at offset and waits for its DCC ACCEPT.
func (m *Manager) resume(ctx context.Context, r Request, name string, offset int64, timeout time.Duration) error {
	k, accepted := key(r.Offer, offset), make(chan struct{})
	m.mu.Lock()
	m.resumes[k] = accepted
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.resumes[k] == accepted {
			delete(m.resumes, k)
		}
	}()
	line := fmt.Sprintf("DCC RESUME %s %d %d %s", quote(name), r.Offer.Port, offset, r.Offer.Token)
	if err := r.Send(strings.TrimSuffix(line, " ")); err != nil {
		return err
	}
	if m.Debug.Enabled() {
		m.Debug.Log("DCC", r.Offer.NetworkID, "DCC RESUME sent to %s offset=%d", r.Offer.Bot, offset)
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-accepted:
		if m.Debug.Enabled() {
			m.Debug.Log("DCC", r.Offer.NetworkID, "DCC ACCEPT from %s offset=%d", r.Offer.Bot, offset)
		}
		return nil
	case <-ctx.Done():
	case <-timer.C:
		if m.Debug.Enabled() {
			m.Debug.Log("DCC", r.Offer.NetworkID, "DCC RESUME timeout %s", r.Offer.Bot)
		}
	}
	return errors.New("DCC RESUME aborted or timed out")
}

func (m *Manager) connect(ctx context.Context, r Request, name string, timeout time.Duration) (net.Conn, error) {
	o := r.Offer
	if o.Port == 0 {
		return m.listen(ctx, r, name, timeout)
	}
	addr := net.JoinHostPort(o.IP, strconv.Itoa(o.Port))
	dialer := &net.Dialer{Timeout: timeout}
	dial := dialer.DialContext
	protocol := "TCP"
	if o.SSL {
		// The dialer timeout also covers the handshake.
		dial = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig()}).DialContext
		protocol = "TLS"
	}
	if m.Debug.Enabled() {
		m.Debug.Log("DCC", o.NetworkID, "dial %s %s timeout=%s", protocol, addr, timeout)
	}
	start := time.Now()
	conn, err := dial(ctx, "tcp", addr)
	if err != nil {
		if m.Debug.Enabled() {
			m.Debug.Log("DCC", o.NetworkID, "dial error %s after %s: %v", addr, time.Since(start), err)
		}
	} else {
		if m.Debug.Enabled() {
			m.Debug.Log("DCC", o.NetworkID, "connected %s after %s", addr, time.Since(start))
		}
	}
	return conn, err
}

// tlsConfig accepts any certificate, because bots sign their own and are found
// by address. Bots built with old OpenSSL offer only RSA key exchange, which Go
// disables by default.
func tlsConfig() *tls.Config {
	suites := []uint16{tls.TLS_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_RSA_WITH_AES_128_CBC_SHA, tls.TLS_RSA_WITH_AES_256_CBC_SHA}
	for _, s := range tls.CipherSuites() {
		suites = append(suites, s.ID)
	}
	return &tls.Config{InsecureSkipVerify: true, CipherSuites: suites}
}

// listen opens a port for a reverse DCC and tells the bot to connect to it.
func (m *Manager) listen(ctx context.Context, r Request, name string, timeout time.Duration) (net.Conn, error) {
	ip, err := m.address(ctx, r.Settings.PublicIP)
	if err != nil {
		return nil, err
	}
	for port := r.Settings.PassivePortMin; port <= r.Settings.PassivePortMax; port++ {
		l, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(port)))
		if errors.Is(err, syscall.EADDRINUSE) {
			continue
		}
		if err != nil {
			return nil, err
		}
		defer l.Close()
		stop := context.AfterFunc(ctx, func() { l.Close() })
		defer stop()
		var total int64
		if r.Offer.TotalBytes != nil {
			total = *r.Offer.TotalBytes
		}
		if err = r.Send(fmt.Sprintf("DCC SEND %s %d %d %d %s", quote(name), ip, port, total, r.Offer.Token)); err != nil {
			return nil, err
		}
		if err = l.(*net.TCPListener).SetDeadline(time.Now().Add(timeout)); err != nil {
			return nil, err
		}
		if m.Debug.Enabled() {
			m.Debug.Log("DCC", r.Offer.NetworkID, "passive listen %s", l.Addr())
		}
		conn, err := l.Accept()
		if err == nil && m.Debug.Enabled() {
			m.Debug.Log("DCC", r.Offer.NetworkID, "passive accepted %s", conn.RemoteAddr())
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			if m.Debug.Enabled() {
				m.Debug.Log("DCC", r.Offer.NetworkID, "passive timeout port=%d", port)
			}
			err = errors.New("Bot did not connect for passive DCC")
		}
		return conn, err
	}
	return nil, errors.New("No passive port available")
}

// address returns the public IPv4 address as the number DCC uses.
func (m *Manager) address(ctx context.Context, override string) (uint32, error) {
	m.mu.Lock()
	text := m.publicIP
	m.mu.Unlock()
	if override != "" {
		text = override
	} else if text == "" {
		var err error
		if text, err = m.lookup(ctx); err != nil {
			return 0, err
		}
	}
	ip, err := netip.ParseAddr(text)
	if err != nil || !ip.Is4() {
		return 0, errors.New("Set DCC_PUBLIC_IP to an IPv4 address")
	}
	if override == "" {
		m.mu.Lock()
		m.publicIP = text
		m.mu.Unlock()
	}
	b := ip.As4()
	return binary.BigEndian.Uint32(b[:]), nil
}

func (m *Manager) lookup(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.lookupURL, nil)
	if err != nil {
		return "", err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", errors.New("Cannot detect public IP")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 64))
	if err != nil || res.StatusCode != http.StatusOK {
		return "", errors.New("Cannot detect public IP")
	}
	return strings.TrimSpace(string(data)), nil
}
