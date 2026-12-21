import { existsSync, mkdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { parse, stringify } from "yaml";
import { z } from "zod";
import { DEFAULT_UI_PREFS, type MuteEntry, type UiPrefs } from "@webircchat/shared";

const header = `# UI preferences synced across browsers and devices (updated automatically).
# Stop the container and delete this file to reset UI preferences, or edit it directly.
`;

const mutePresetSchema = z.enum(["15m", "1h", "3h", "8h", "24h", "forever"]);
const muteEntrySchema = z.object({
  until: z.number().int().positive().nullable(),
  preset: mutePresetSchema.default("forever"),
});
const uiPrefsPatchSchema = z
  .object({
    monospace: z.boolean().optional(),
    showEvents: z.boolean().optional(),
    hideAnnounces: z.boolean().optional(),
    streamerMode: z.boolean().optional(),
    onboardingDismissed: z.boolean().optional(),
    userListOpen: z.boolean().optional(),
    networkSort: z.enum(["alpha", "manual"]).optional(),
    networkOrder: z.array(z.string()).optional(),
    muted: z.record(z.string(), muteEntrySchema).optional(),
    keepUnread: z.array(z.string()).optional(),
    hidden: z.array(z.string()).optional(),
  })
  .strict();

function uniqueStrings(list: string[]) {
  return [...new Set(list.filter((s) => typeof s === "string" && s.length > 0))];
}

function pruneMuted(
  muted: Record<string, MuteEntry>,
  now = Date.now(),
): { next: Record<string, MuteEntry>; changed: boolean } {
  const next: Record<string, MuteEntry> = {};
  let changed = false;
  for (const [key, entry] of Object.entries(muted)) {
    if (entry.until !== null && entry.until <= now) {
      changed = true;
      continue;
    }
    next[key] = entry;
  }
  return { next, changed };
}

export class UiPrefsStore {
  private path: string;
  private data: UiPrefs = { ...DEFAULT_UI_PREFS, networkOrder: [], muted: {}, keepUnread: [], hidden: [] };
  private initialized = false;

  constructor(private configDir: string) {
    mkdirSync(configDir, { recursive: true });
    this.path = join(configDir, "ui.yml");
    this.load();
  }

  private load() {
    if (!existsSync(this.path)) return;
    this.initialized = true;
    try {
      const raw = parse(readFileSync(this.path, "utf8"));
      if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
        throw Error("Expected a YAML mapping");
      }
      const parsed = uiPrefsPatchSchema.safeParse(raw);
      if (!parsed.success) {
        console.warn(`Cannot parse ${this.path}: ${parsed.error.issues[0]?.message ?? "invalid schema"}`);
        return;
      }
      const merged: UiPrefs = {
        ...DEFAULT_UI_PREFS,
        ...parsed.data,
        networkOrder: uniqueStrings(parsed.data.networkOrder ?? []),
        muted: parsed.data.muted ?? {},
        keepUnread: uniqueStrings(parsed.data.keepUnread ?? []),
        hidden: uniqueStrings(parsed.data.hidden ?? []),
      };
      const { next, changed } = pruneMuted(merged.muted);
      merged.muted = next;
      this.data = merged;
      if (changed) this.save();
    } catch (error) {
      console.warn(`Cannot read or parse ${this.path}. Check file permissions and YAML syntax.`, error);
    }
  }

  isInitialized() {
    return this.initialized;
  }

  get(): UiPrefs {
    const { next, changed } = pruneMuted(this.data.muted);
    if (changed) {
      this.data = { ...this.data, muted: next };
      this.save();
    }
    return this.data;
  }

  update(input: unknown): UiPrefs {
    const patch = uiPrefsPatchSchema.parse(input);
    const merged: UiPrefs = {
      ...this.get(),
      ...patch,
      networkOrder: patch.networkOrder !== undefined ? uniqueStrings(patch.networkOrder) : this.data.networkOrder,
      muted: patch.muted !== undefined ? pruneMuted(patch.muted).next : this.data.muted,
      keepUnread: patch.keepUnread !== undefined ? uniqueStrings(patch.keepUnread) : this.data.keepUnread,
      hidden: patch.hidden !== undefined ? uniqueStrings(patch.hidden) : this.data.hidden,
    };
    this.data = merged;
    this.initialized = true;
    this.save();
    return this.data;
  }

  private save() {
    const tmp = join(this.configDir, ".ui.yml.tmp");
    writeFileSync(tmp, header + stringify(this.data, { singleQuote: false }));
    renameSync(tmp, this.path);
  }

  reset() {
    this.data = { ...DEFAULT_UI_PREFS, networkOrder: [], muted: {}, keepUnread: [], hidden: [] };
    this.initialized = false;
    try {
      rmSync(this.path, { force: true });
    } catch {
      /* ignore */
    }
  }
}
