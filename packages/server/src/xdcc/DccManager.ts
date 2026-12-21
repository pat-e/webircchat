import net from "node:net";
import tls from "node:tls";
import fs from "node:fs/promises";
import path from "node:path";
import { once } from "node:events";
import { setTimeout as delay } from "node:timers/promises";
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
      socket.on("error", () => {});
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
      const start = Date.now(),
        offset = count;
      let last = start,
        lastBytes = count,
        lastDataAt = start,
        lastAckAt = 0,
        lastAcked = count,
        stalled = false;
      const makeAck = (bytes: number) => {
        const ack = Buffer.alloc(
          total !== null && total > 0xffffffff ? 8 : 4,
        );
        if (ack.length === 8) ack.writeBigUInt64BE(BigInt(bytes));
        else ack.writeUInt32BE(bytes >>> 0);
        return ack;
      };
      const sendAck = () => {
        if (!socket || socket.destroyed || !socket.writable) return;
        // Never block the reader loop waiting for ACK backpressure: fast XDCC bots
        // often ignore intermediate ACKs until EOF, and awaiting socket.write()
        // fills both TCP buffers and deadlocks the transfer.
        if (socket.writableLength >= 16384) return;
        socket.write(makeAck(count));
        lastAcked = count;
        lastAckAt = Date.now();
      };
      const heartbeat = setInterval(() => {
        if (abort.aborted) return;
        if (Date.now() - lastDataAt >= 3000 && !stalled) {
          stalled = true;
          progress({
            receivedBytes: count,
            speedBps: 0,
            etaSeconds: null,
            statusMessage: "Stalled — waiting for data...",
          });
        }
      }, 1000);
      try {
        progress({ status: "downloading", statusMessage: "Receiving" });
        if (total !== 0)
          for await (const chunk of socket.iterator({
            destroyOnReturn: false,
          })) {
            abort.throwIfAborted();
            count += chunk.length;
            if (total !== null && count > total)
              throw Error("DCC size exceeded");
            let written = 0;
            while (written < chunk.length) {
              const res = await file.write(
                chunk,
                written,
                chunk.length - written,
              );
              if (!res.bytesWritten) throw Error("Short write to partial file");
              written += res.bytesWritten;
            }
            const now = Date.now();
            lastDataAt = now;
            if (s.speedLimitKBps) {
              const wait =
                ((count - offset) * 1000) / (1024 * s.speedLimitKBps) -
                (now - start);
              if (wait > 0) {
                socket.setTimeout(0);
                await delay(wait, undefined, { signal: abort });
                socket.setTimeout(dataTimeout);
              }
            }
            if (
              count !== total &&
              (count - lastAcked >= 262144 || now - lastAckAt >= 200)
            )
              sendAck();
            if (stalled || now - last >= 500 || count === total) {
              const elapsedMs = Math.max(1, now - last);
              const recentBps =
                elapsedMs >= 200
                  ? Math.round(((count - lastBytes) * 1000) / elapsedMs)
                  : Math.round(
                      ((count - offset) * 1000) / Math.max(1, now - start),
                    );
              progress({
                receivedBytes: count,
                speedBps: recentBps,
                etaSeconds:
                  total && recentBps
                    ? Math.ceil((total - count) / recentBps)
                    : null,
                ...(stalled ? { statusMessage: "Receiving" } : {}),
              });
              stalled = false;
              last = now;
              lastBytes = count;
            }
            if (count === total) break;
          }
      } finally {
        clearInterval(heartbeat);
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
          socket!.write(makeAck(count), done);
        });
        socket.end();
      }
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
