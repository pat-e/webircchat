import { readFileSync } from "node:fs";
import { readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { parse } from "yaml";
import { z } from "zod";
import {
  CHANNEL_REQUEST_RULES,
  type ChannelRequestRule,
} from "@webircchat/shared";
import { atom, line } from "./config";

const imageFile = resolve(__dirname, "../../../request-rules.yml");
const template = `# Set false to disable built-in manual request rules.
includeBuiltIn: true
rules: []
`;
const trimmedAtom = line.trim().pipe(atom);
const requiredLine = line.trim().min(1);
const entry = z.object({
  host: line.trim().optional(),
  announceChannel: trimmedAtom.pipe(z.string().regex(/^[#&+!].+/)),
  requestChannel: trimmedAtom,
  commandPrefix: requiredLine,
  sslCommandPrefix: requiredLine.optional(),
  note: requiredLine.optional(),
});

export async function seedRequestRules(
  configDir: string,
  imagePath = imageFile,
) {
  const path = join(configDir, "request-rules.yml");
  try {
    const source = await readFile(imagePath, "utf8").catch((error) => {
      if (error.code !== "ENOENT") throw error;
      return template;
    });
    await writeFile(path, source, { flag: "wx" });
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "EEXIST")
      console.warn(`Could not seed ${path}`, error);
  }
}

const key = (rule: Pick<ChannelRequestRule, "host" | "announceChannel">) =>
  `${(rule.host || "").toLowerCase()}|${rule.announceChannel.toLowerCase()}`;

export function loadRequestRules(configDir: string, imagePath = imageFile) {
  const configPath = join(configDir, "request-rules.yml");
  let includeBuiltIn = true;
  const rules = new Map<string, ChannelRequestRule>();
  const warnings: string[] = [];
  for (const path of [imagePath, configPath]) {
    let doc;
    try {
      doc = parse(readFileSync(path, "utf8"));
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT")
        warnings.push(
          `Cannot read or parse ${path}. Check file permissions and YAML syntax.`,
        );
      continue;
    }
    if (!doc || typeof doc !== "object" || Array.isArray(doc)) {
      warnings.push(`${path} must contain a YAML mapping.`);
      continue;
    }
    if (typeof doc.includeBuiltIn === "boolean")
      includeBuiltIn = doc.includeBuiltIn;
    else if (doc.includeBuiltIn !== undefined)
      warnings.push(`${path}: includeBuiltIn must be true or false.`);
    if (doc.rules === undefined) continue;
    if (!Array.isArray(doc.rules)) {
      warnings.push(`${path}: rules must be a list.`);
      continue;
    }
    for (const [index, raw] of doc.rules.entries()) {
      const result = entry.safeParse(raw);
      if (!result.success) {
        const issue = result.error.issues[0];
        warnings.push(
          `${path}: skipped rule ${index + 1} (${issue.path.join(".") || "entry"}: ${issue.message}).`,
        );
        continue;
      }
      const { announceChannel, requestChannel, commandPrefix } = result.data;
      const id = key(result.data);
      const note =
        result.data.note ??
        `Packs announced in ${announceChannel} are requested manually in ${requestChannel} using ${commandPrefix}.`;
      rules.set(id, { ...result.data, id, note });
    }
  }
  if (includeBuiltIn)
    for (const p of CHANNEL_REQUEST_RULES)
      if (!rules.has(key(p))) rules.set(key(p), p);
  const warning = warnings.join(" ") || undefined;
  if (warning) console.warn(warning);
  return {
    rules: [...rules.values()],
    includeBuiltIn,
    configPath,
    warning,
  };
}
