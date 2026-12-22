import net from "node:net";
import tls from "node:tls";
import fs from "node:fs/promises";
import path from "node:path";
import { once } from "node:events";
import type { Settings, PendingDccOffer, Transfer } from "@webircchat/shared";
import { config } from "../config";
export type Offer = Omit<PendingDccOffer, "id" | "expiresAt">;
export function sanitizeFilename(name: string) {
  const base = path.posix
    .basename(name.replaceAll("\\", "/"))
    .replace(/[\x00-\x1f\x7f"<>:|?*]/g, "")
    .trim();
  if (!base || base === "." || base === ".." || Buffer.byteLength(base) > 230)
    throw Error("Invalid filename");
  return base;
}
function address(ip: string) {
  if (net.isIP(ip)) return ip;
  if (!/^\d+$/.test(ip) || +ip > 0xffffffff) throw Error("Invalid IP");
  return [24, 16, 8, 0].map((n) => (+ip >>> n) & 255).join(".");
}
export function parseDcc(networkId: string, bot: string, text: string) {
  const match = text
    .replaceAll("\x01", "")
    .match(/^(?:DCC )?(SSEND|SEND|ACCEPT) (?:"([^"]+)"|(\S+))\s+(.+)$/i);
  if (!match) throw Error("Malformed DCC");
  const filename = sanitizeFilename(match[2] || match[3]),
    args = match[4].trim().split(/\s+/);
  const cmd = match[1].toUpperCase();
  const accept = cmd === "ACCEPT";
  const ssl = cmd === "SSEND";
  const ip = accept ? "" : address(args.shift()!);
  const [p, s, token] = args,
    port = Number(p),
    totalBytes = s === undefined ? null : Number(s);
  if (
    !Number.isInteger(port) ||
    port < 0 ||
    port > 65535 ||
    (!port && !token) ||
    args.length > 3 ||
    (totalBytes !== null &&
      (!Number.isSafeInteger(totalBytes) || totalBytes < 0))
  )
    throw Error("Invalid DCC parameters");
  return { networkId, bot, filename, port, totalBytes, ip, token, accept, ssl };
}
export async function finishFile(source: string, dir: string, name: string) {
  const { name: stem, ext } = path.parse(sanitizeFilename(name));
  for (let i = 0; ; i++) {
    const dest = path.join(dir, stem + (i ? " (" + i + ")" : "") + ext);
    try {
      await (await fs.open(dest, "wx")).close();
    } catch (e: any) {
      if (e.code === "EEXIST") continue;
      throw e;
    }
    try {
      try {
        await fs.rename(source, dest);
      } catch (e: any) {
        if (e.code !== "EXDEV") throw e;
        await fs.copyFile(source, dest);
        await fs.unlink(source);
      }
      return dest;
    } catch (e) {
      await fs.unlink(dest).catch(() => {});
      throw e;
    }
  }
}
let cachedIp = "";
async function publicIp(ip: string) {
  if (!ip && !cachedIp) {
    const r = await fetch("https://api.ipify.org", {
      signal: AbortSignal.timeout(6000),
    });
    if (!r.ok) throw Error("Cannot detect public IP");
    cachedIp = (await r.text()).trim();
  }
  ip ||= cachedIp;
  if (!net.isIPv4(ip)) throw Error("Set DCC_PUBLIC_IP to an IPv4 address");
  return ip.split(".").reduce((n, x) => n * 256 + Number(x), 0);
}
const batchBytes = 2 * 1024 * 1024;
const highWaterBytes = 8 * 1024 * 1024;

function makeAck(total: number | null, bytes: number) {
  const ack = Buffer.alloc(total !== null && total > 0xffffffff ? 8 : 4);
  if (ack.length === 8) ack.writeBigUInt64BE(BigInt(bytes));
  else ack.writeUInt32BE(bytes >>> 0);
  return ack;
}

async function writeBatch(
  file: fs.FileHandle,
  chunks: Buffer[],
  bytes: number,
) {
  while (bytes) {
    const { bytesWritten } = await file.writev(chunks);
    if (!bytesWritten) throw Error("Short write to partial file");
    bytes -= bytesWritten;
    if (!bytes) return;
    // A short write can stop in the middle of any vector element.
    let skip = bytesWritten,
      i = 0;
    while (skip >= chunks[i].length) skip -= chunks[i++].length;
    chunks = chunks.slice(i);
    if (skip) chunks[0] = chunks[0].subarray(skip);
  }
}

async function receiveData(
  socket: net.Socket,
  file: fs.FileHandle,
  offset: number,
  total: number | null,
  speedLimitKBps: number,
  dataTimeout: number,
  abort: AbortSignal,
  progress: (p: Partial<Transfer>) => void,
) {
  abort.throwIfAborted();
  if (socket.destroyed)
    throw socket.errored ?? Error("Incomplete DCC transfer");
  if (total === 0) return 0;

  const start = Date.now();
  let received = offset,
    written = offset,
    lastAcked = offset,
    lastBytes = offset;
  let lastDataAt = start,
    lastAckAt = start,
    last = start,
    stalled = false;
  let pending: Buffer[] = [],
    queued = 0,
    ended = false;
  let failure: Error | undefined;
  let wake: (() => void) | undefined;

  // Only the writer waits. Data events keep filling the next batch during writev.
  async function wait(ms: number) {
    await new Promise<void>((resolve) => {
      const timer = setTimeout(resolve, ms);
      wake = () => {
        clearTimeout(timer);
        resolve();
      };
    });
    wake = undefined;
  }
  function stopReading() {
    ended = true;
    socket.pause();
    socket.setTimeout(0);
    wake?.();
  }
  function onClose() {
    if (!ended) failure ??= socket.errored ?? Error("Incomplete DCC transfer");
    stopReading();
  }
  function aheadMs(now: number) {
    return (
      ((received - offset) * 1000) / (1024 * speedLimitKBps) - (now - start)
    );
  }
  function onData(chunk: Buffer) {
    if (total !== null && received + chunk.length > total) {
      failure = Error("DCC size exceeded");
      stopReading();
      return;
    }
    lastDataAt = Date.now();
    received += chunk.length;
    pending.push(chunk);
    queued += chunk.length;
    if (received === total) return stopReading();
    if (
      received - written >= highWaterBytes ||
      pending.length >= 1024 ||
      (speedLimitKBps && aheadMs(lastDataAt) >= 20)
    ) {
      socket.pause();
      socket.setTimeout(0);
      wake?.();
    } else if (queued >= batchBytes) wake?.();
  }
  const heartbeat = setInterval(() => {
    if (
      !ended &&
      !socket.isPaused() &&
      !stalled &&
      Date.now() - lastDataAt >= 3000
    ) {
      stalled = true;
      progress({
        receivedBytes: written,
        speedBps: 0,
        etaSeconds: null,
        statusMessage: "Stalled — waiting for data...",
      });
    }
  }, 1000);
  socket.on("end", stopReading);
  socket.on("close", onClose);
  socket.on("data", onData);
  socket.resume(); // Reverse connections start paused.
  try {
    while (!ended || queued) {
      // Flush small bursts even if a strict sender is waiting for its ACK.
      if (!ended && !socket.isPaused() && queued < batchBytes) {
        const ms =
          written === lastAcked
            ? 200
            : Math.max(1, lastAckAt + 200 - Date.now());
        await wait(ms);
      }
      if (queued) {
        const chunks = pending,
          bytes = queued;
        pending = [];
        queued = 0;
        await writeBatch(file, chunks, bytes);
        written += bytes;
      }
      // Drain accepted bytes on abort or disconnect, without waiting on the limiter.
      if (failure || abort.aborted) {
        ended = true;
        continue;
      }
      if (speedLimitKBps && (socket.isPaused() || ended)) {
        let ms;
        while (!failure && !abort.aborted && (ms = aheadMs(Date.now())) >= 1)
          await wait(Math.min(ms, 2 ** 31 - 1));
        if (failure || abort.aborted) continue;
      }
      if (!ended && socket.isPaused()) {
        socket.setTimeout(dataTimeout);
        socket.resume();
      }
      const now = Date.now();
      if (
        !ended &&
        written !== lastAcked &&
        (now - lastAckAt >= 200 ||
          (written - lastAcked >= 4 * 1024 * 1024 && now - lastAckAt >= 50))
      ) {
        // Bots may ignore ACKs until EOF. Never wait for the TCP send buffer.
        lastAckAt = now;
        if (socket.writable && socket.writableLength < 16384) {
          socket.write(makeAck(total, written));
          lastAcked = written;
        }
      }
      if (
        written !== lastBytes &&
        (stalled || now - last >= 500 || written === total)
      ) {
        const elapsedMs = Math.max(1, now - last);
        const recentBps =
          elapsedMs >= 200
            ? Math.round(((written - lastBytes) * 1000) / elapsedMs)
            : Math.round(
                ((written - offset) * 1000) / Math.max(1, now - start),
              );
        progress({
          receivedBytes: written,
          speedBps: recentBps,
          etaSeconds:
            total && recentBps
              ? Math.ceil((total - written) / recentBps)
              : null,
          ...(stalled ? { statusMessage: "Receiving" } : {}),
        });
        stalled = false;
        last = now;
        lastBytes = written;
      }
    }
    abort.throwIfAborted();
    if (failure) throw failure;
    return written;
  } finally {
    clearInterval(heartbeat);
    socket.pause();
    socket.off("data", onData);
    socket.off("end", stopReading);
    socket.off("close", onClose);
  }
}

export class DccManager {
  private resumes = new Map<string, () => void>();
  private paths = new Set<string>();
  constructor(readonly dirs = config) {}
  private key(o: Offer, offset: number) {
    return JSON.stringify([
      o.networkId,
      o.bot.toLowerCase(),
      o.filename,
      o.port,
      o.token,
      offset,
    ]);
  }
  accept(o: Offer) {
    this.resumes.get(this.key(o, o.totalBytes!))?.();
  }
  async receive(
    o: Offer,
    s: Settings,
    send: (line: string) => void,
    progress: (p: Partial<Transfer>) => void,
    abort: AbortSignal,
    keepInIncomplete = false,
  ) {
    const name = sanitizeFilename(o.filename),
      total = o.totalBytes;
    const source = path.join(this.dirs.incompleteDir, name);
    if (this.paths.has(source)) throw Error("Partial file in use");
    this.paths.add(source);
    let socket: net.Socket | undefined, server: net.Server | undefined;
    const stop = () => {
      socket?.destroy();
      server?.close();
    };
    abort.addEventListener("abort", stop);
    const timeout = s.requestTimeoutSec * 1000;
    const quoted = name.includes(" ") ? '"' + name + '"' : name;
    try {
      abort.throwIfAborted();
      if (!o.port && !s.passiveDccEnabled) throw Error("Passive DCC disabled");
      if (!o.port && o.ssl)
        throw Error("Passive SSL DCC (reverse SSEND) is not supported");
      await Promise.all(
        [this.dirs.downloadDir, this.dirs.incompleteDir].map((d) =>
          fs.mkdir(d, { recursive: true }),
        ),
      );
      const stat = await fs.lstat(source).catch((e) => {
        if (e.code !== "ENOENT") throw e;
      });
      if (stat && !stat.isFile()) throw Error("Invalid partial file");
      let count = stat && total && stat.size < total ? stat.size : 0;
      progress({
        filename: name,
        totalBytes: total,
        receivedBytes: count,
        incompletePath: source,
        mode: o.port
          ? o.ssl
            ? "active_ssl"
            : "active"
          : o.ssl
            ? "passive_ssl"
            : "passive",
      });
      if (count) {
        const key = this.key(o, count);
        try {
          await new Promise<void>((resolve, reject) => {
            const signal = AbortSignal.any([
              abort,
              AbortSignal.timeout(timeout),
            ]);
            signal.throwIfAborted();
            signal.addEventListener(
              "abort",
              () => reject(Error("DCC RESUME aborted or timed out")),
              { once: true },
            );
            this.resumes.set(key, resolve);
            send(
              "DCC RESUME " +
                quoted +
                " " +
                o.port +
                " " +
                count +
                (o.token ? " " + o.token : ""),
            );
          });
        } finally {
          this.resumes.delete(key);
        }
      }
      abort.throwIfAborted();
      const signal = AbortSignal.any([abort, AbortSignal.timeout(timeout)]);
      if (o.port) {
        if (o.ssl) {
          const tlsSock = tls.connect({
            host: o.ip,
            port: o.port,
            rejectUnauthorized: false,
          });
          socket = tlsSock;
          await once(tlsSock, "secureConnect", { signal });
        } else {
          socket = net.createConnection({ host: o.ip, port: o.port });
          await once(socket, "connect", { signal });
        }
      } else {
        const ip = await publicIp(s.publicIp);
        for (let port = s.passivePortMin; port <= s.passivePortMax; port++) {
          signal.throwIfAborted();
          server = net.createServer({ pauseOnConnect: true });
          try {
            server.listen(port, "0.0.0.0");
            await once(server, "listening", { signal });
          } catch (e: any) {
            server.close();
            if (e.code === "EADDRINUSE") continue;
            throw e;
          }
          server.maxConnections = 1;
          send(
            "DCC SEND " +
              quoted +
              " " +
              ip +
              " " +
              port +
              " " +
              (total ?? 0) +
              " " +
              o.token,
          );
          [socket] = (await once(server, "connection", { signal })) as [
            net.Socket,
          ];
          server.close();
          break;
        }
        if (!socket) throw Error("No passive port available");
      }
      // Read socket.errored on close, including errors during fs.open().
      socket.on("error", () => {});
      // Unknown-size sends end with FIN. Keep the write side for the final ACK.
      socket.allowHalfOpen = true;
      socket.setNoDelay(true);
      const dataTimeout = Math.min(timeout, 30_000);
      socket.setTimeout(dataTimeout, () =>
        socket?.destroy(Error("DCC idle timeout")),
      );
      abort.throwIfAborted();
      const file = await fs.open(
        source,
        (count ? fs.constants.O_APPEND : fs.constants.O_TRUNC) |
          fs.constants.O_WRONLY |
          fs.constants.O_CREAT |
          fs.constants.O_NOFOLLOW,
      );
      try {
        progress({ status: "downloading", statusMessage: "Receiving" });
        count = await receiveData(
          socket,
          file,
          count,
          total,
          s.speedLimitKBps,
          dataTimeout,
          abort,
          progress,
        );
      } finally {
        await file.close();
      }
      abort.throwIfAborted();
      if (total !== null && count !== total)
        throw Error("Incomplete DCC transfer");
      if (socket && !socket.destroyed && socket.writable) {
        await new Promise<void>((resolve) => {
          const done = () => {
            clearTimeout(flushTimer);
            resolve();
          };
          const flushTimer = setTimeout(done, 1000);
          socket!.write(makeAck(total, count), done);
        });
        socket.end();
      }
      abort.throwIfAborted();
      if (keepInIncomplete) {
        return {
          localPath: source,
          receivedBytes: count,
          totalBytes: count,
          incompletePath: source,
        };
      }
      const localPath = await finishFile(source, this.dirs.downloadDir, name);
      return {
        localPath,
        receivedBytes: count,
        totalBytes: count,
        incompletePath: null,
      };
    } finally {
      stop();
      abort.removeEventListener("abort", stop);
      this.paths.delete(source);
    }
  }
}
