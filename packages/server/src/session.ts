import { renameSync, writeFileSync } from "node:fs";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { parse, stringify } from "yaml";
import type { Network } from "@webircchat/shared";
import { atom } from "./config";

const header = `# Active IRC session snapshot (updated automatically as you join or part channels).
# Stop the container and delete this file for a clean start, or edit it to change
# which servers and channels reconnect on the next startup.
`;

export type Session = Map<string, { connected: boolean; channels: string[] }>;

export function uniqueChannels(names: string[]) {
  const seen = new Set<string>();
  return names.filter((name) => {
    const key = name.toLowerCase();
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

function channels(value: unknown) {
  if (!Array.isArray(value)) return [];
  const names: string[] = [];
  for (const raw of value) {
    if (typeof raw !== "string") continue;
    const name = raw.trim();
    if (atom.safeParse(name).success)
      names.push(/^[#&]/.test(name) ? name : "#" + name);
  }
  return uniqueChannels(names);
}

export async function loadSession(configDir: string, networks: Network[]) {
  const path = join(configDir, "session.yml");
  try {
    const doc = parse(await readFile(path, "utf8"));
    if (!Array.isArray(doc?.networks)) throw Error("Expected a networks list");
    const session: Session = new Map();
    const byId = new Map(networks.map((n) => [n.id, n]));
    // Reserve exact matches before assigning host-only entries.
    for (const exact of [true, false])
      for (const entry of doc.networks) {
        const match = byId.get(entry?.id);
        if (!!match !== exact) continue;
        const n =
          match ??
          networks.find(
            (n) =>
              !session.has(n.id) &&
              typeof entry?.host === "string" &&
              n.host.toLowerCase() === entry.host.trim().toLowerCase(),
          );
        if (n)
          session.set(n.id, {
            connected: entry.connected !== false,
            channels: channels(entry.channels),
          });
      }
    return session;
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "ENOENT")
      console.warn(
        `Cannot read or parse ${path}. Check file permissions and YAML syntax.`,
      );
    return null;
  }
}

export function saveSession(
  configDir: string,
  networks: Network[],
  session: Session,
) {
  const rows = networks.flatMap(({ id, name, host }) => {
    const entry = session.get(id);
    return entry ? [{ id, name, host, ...entry }] : [];
  });
  const tmp = join(configDir, ".session.yml.tmp");
  writeFileSync(
    tmp,
    header + stringify({ networks: rows }, { singleQuote: false }),
  );
  renameSync(tmp, join(configDir, "session.yml"));
}
