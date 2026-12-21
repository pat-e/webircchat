import { rmSync } from "node:fs";
import { readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { parse, parseDocument, stringify } from "yaml";
import { z } from "zod";
import type { NetworkPreset } from "@webircchat/shared";
import { atom, line } from "./config";

const imageFile = resolve(__dirname, "../../../presets.yml");
const manualImageFile = resolve(__dirname, "../../../presets_manual.yml");

async function readOptional(path: string) {
  try {
    return await readFile(path, "utf8");
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
    return undefined;
  }
}

const entry = z.object({
  name: line.trim().min(1),
  host: atom,
  port: z.number().int().min(1).max(65535).optional(),
  tls: z.boolean().default(true),
  rejectUnauthorized: z.boolean().optional(),
  language: line.trim().min(1).optional(),
  autoJoin: z.array(atom).optional(),
});

export async function seedPresets(
  configDir: string,
  imagePath = imageFile,
  manualImagePath = manualImageFile,
) {
  const path = join(configDir, "presets.yml");
  const manual = join(configDir, "presets_manual.yml");
  try {
    const current = await readOptional(path);
    if (current === undefined)
      await writeFile(path, await readFile(imagePath), { flag: "wx" });
    if ((await readOptional(manual)) !== undefined) return;

    const legacy = current && parseDocument(current);
    if (
      legacy &&
      !legacy.errors.length &&
      legacy.get("includeBuiltIn") === true
    ) {
      const { presets = [] } = legacy.toJS();
      if (!Array.isArray(presets)) throw new Error("Expected a presets list");
      const defaults = await readFile(imagePath);
      // Save custom entries before replacing the old combined file.
      if (presets.length) {
        const source =
          "# Custom overrides for presets.yml. Factory Reset deletes this file.\n" +
          stringify({ includeDefaults: true, presets });
        await writeFile(manual, source, { flag: "wx" });
      }
      await writeFile(path, defaults);
      if (presets.length) return;
    }
    await writeFile(manual, await readFile(manualImagePath), { flag: "wx" });
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== "EEXIST")
      console.warn(`Could not seed presets in ${configDir}`, error);
  }
}

export async function resetManualPresets(configDir: string) {
  const path = join(configDir, "presets.yml");
  if ((await readOptional(path)) === undefined)
    await writeFile(path, await readFile(imageFile), { flag: "wx" });
  rmSync(join(configDir, "presets_manual.yml"), { force: true });
}

export async function loadPresets(configDir: string, imagePath = imageFile) {
  const configPath = join(configDir, "presets.yml");
  const manualPath = join(configDir, "presets_manual.yml");
  let includeDefaults = true;
  const presets = new Map<string, NetworkPreset>();
  const warnings: string[] = [];
  for (const builtIn of [true, false]) {
    let path = builtIn ? configPath : manualPath;
    let doc;
    try {
      let source = await readOptional(path);
      if (source === undefined) {
        if (!builtIn) continue;
        path = imagePath;
        source = await readFile(path, "utf8");
      }
      doc = parse(source);
    } catch {
      warnings.push(
        `Cannot read or parse ${path}. Check file permissions and YAML syntax.`,
      );
      continue;
    }
    if (!doc || typeof doc !== "object" || Array.isArray(doc)) {
      warnings.push(`${path} must contain a YAML mapping.`);
      continue;
    }
    if (!builtIn) {
      const flag =
        doc.includeDefaults === undefined
          ? doc.includeBuiltIn
          : doc.includeDefaults;
      if (typeof flag === "boolean") includeDefaults = flag;
      else if (flag !== undefined)
        warnings.push(`${path}: includeDefaults must be true or false.`);
      if (!includeDefaults) presets.clear();
    }
    if (doc.presets === undefined) continue;
    if (!Array.isArray(doc.presets)) {
      warnings.push(`${path}: presets must be a list.`);
      continue;
    }
    for (const [index, raw] of doc.presets.entries()) {
      const result = entry.safeParse(raw);
      if (!result.success) {
        const issue = result.error.issues[0];
        warnings.push(
          `${path}: skipped preset ${index + 1} (${issue.path.join(".") || "entry"}: ${issue.message}).`,
        );
        continue;
      }
      const { host, tls, port = tls ? 6697 : 6667 } = result.data;
      const id = `${host.toLowerCase()}:${port}`;
      presets.set(id, { ...result.data, port, id, builtIn });
    }
  }
  const warning = warnings.join(" ") || undefined;
  if (warning) console.warn(warning);
  return {
    presets: [...presets.values()],
    includeDefaults,
    manualPath,
    configPath,
    warning,
  };
}
