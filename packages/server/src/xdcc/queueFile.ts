import { randomUUID } from "node:crypto";
import { readFileSync, renameSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { parse, stringify } from "yaml";
import { z } from "zod";
import type { Transfer } from "@webircchat/shared";
import { atom } from "../config";

const name = "downloads-queue.yml";
const header = `# Active, queued and paused XDCC transfers (updated automatically).
# Stop the container and delete this file to discard pending transfers on next start.
# While stopped, remove individual entries or edit autoResume: true or false (default).
`;

const entry = z.object({
  id: atom.default(() => randomUUID()),
  networkId: atom,
  channel: atom.or(z.literal("")).default(""),
  bot: atom,
  packNumber: z.number().int().nonnegative(),
  filename: z.string().default(""),
  autoResume: z.boolean().default(false),
});
export type QueueEntry = z.infer<typeof entry>;

export function loadQueue(configDir: string) {
  const path = join(configDir, name);
  try {
    const doc = parse(readFileSync(path, "utf8"));
    const rows = z.array(entry).parse(doc?.downloads);
    const entries = new Map(rows.map((row) => [row.id, row]));
    if (entries.size !== rows.length) throw Error("Duplicate transfer ID");
    return entries;
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") return null;
    console.warn(`Cannot read or parse ${path}. Pausing pending downloads.`);
    return undefined;
  }
}

export function saveQueue(configDir: string, transfers: Transfer[]) {
  const downloads = transfers.map(
    ({ id, networkId, channel, bot, packNumber, filename, autoResume }) => ({
      id,
      networkId,
      channel,
      bot,
      packNumber,
      filename,
      autoResume,
    }),
  );
  const tmp = join(configDir, "." + name + ".tmp");
  writeFileSync(tmp, header + stringify({ downloads }, { singleQuote: false }));
  renameSync(tmp, join(configDir, name));
}
