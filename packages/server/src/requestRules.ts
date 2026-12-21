import { readFileSync } from "node:fs";
import { readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { parse } from "yaml";
import { z } from "zod";
import type { ChannelRequestRule } from "@webircchat/shared";
import { atom, line } from "./config";

const imageFile = resolve(__dirname, "../../../request-rules.yml");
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
    const source = await readFile(imagePath);
    try {
      await writeFile(path, source, { flag: "wx" });
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
      const legacy = parse(await readFile(path, "utf8"));
      if (
        legacy?.includeBuiltIn === true &&
        Array.isArray(legacy.rules) &&
        legacy.rules.length === 0
      )
        await writeFile(path, source);
    }
  } catch (error) {
    console.warn(`Could not seed ${path}`, error);
  }
}

const key = (rule: Pick<ChannelRequestRule, "host" | "announceChannel">) =>
  `${(rule.host || "").toLowerCase()}|${rule.announceChannel.toLowerCase()}`;

export function loadRequestRules(configDir: string, imagePath = imageFile) {
  const configPath = join(configDir, "request-rules.yml");
  const rules = new Map<string, ChannelRequestRule>();
  const warnings: string[] = [];
  let path = configPath;
  let doc;
  try {
    let source;
    try {
      source = readFileSync(path, "utf8");
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
      path = imagePath;
      source = readFileSync(path, "utf8");
    }
    doc = parse(source);
  } catch {
    warnings.push(
      `Cannot read or parse ${path}. Check file permissions and YAML syntax.`,
    );
  }
  if (
    !warnings.length &&
    (!doc || typeof doc !== "object" || Array.isArray(doc))
  )
    warnings.push(`${path} must contain a YAML mapping.`);
  else if (doc?.rules !== undefined && !Array.isArray(doc.rules))
    warnings.push(`${path}: rules must be a list.`);
  else if (doc?.rules) {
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
  const warning = warnings.join(" ") || undefined;
  if (warning) console.warn(warning);
  return {
    rules: [...rules.values()],
    configPath,
    warning,
  };
}
