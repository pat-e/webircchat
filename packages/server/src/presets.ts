import { readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { parse } from "yaml";
import { z } from "zod";
import {
  BUILTIN_NETWORK_PRESETS,
  type NetworkPreset,
} from "@webircchat/shared";
import { atom, line } from "./config";

const imageFile = resolve(__dirname, "../../../presets.yml");
const template = `# Set false to hide built-in networks.
includeBuiltIn: true
# Replace [] with a list of networks (name, host, optional port, tls and autoJoin).
presets: []
`;
const entry = z.object({
  name: line.trim().min(1),
  host: atom,
  port: z.number().int().min(1).max(65535).optional(),
  tls: z.boolean().default(true),
  rejectUnauthorized: z.boolean().optional(),
  language: line.trim().min(1).optional(),
  autoJoin: z.array(atom).optional(),
});

export async function seedPresets(configDir: string, imagePath = imageFile) {
  const path = join(configDir, "presets.yml");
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

const key = (p: NetworkPreset) => `${p.host.toLowerCase()}:${p.port}`;

export async function loadPresets(configDir: string, imagePath = imageFile) {
  const configPath = join(configDir, "presets.yml");
  let includeBuiltIn = true;
  const presets = new Map<string, NetworkPreset>();
  const warnings: string[] = [];
  for (const path of [imagePath, configPath]) {
    let doc;
    try {
      doc = parse(await readFile(path, "utf8"));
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
      presets.set(id, { ...result.data, port, id });
    }
  }
  if (includeBuiltIn)
    for (const p of BUILTIN_NETWORK_PRESETS)
      if (!presets.has(key(p))) presets.set(key(p), p);
  const warning = warnings.join(" ") || undefined;
  if (warning) console.warn(warning);
  return {
    presets: [...presets.values()],
    includeBuiltIn,
    configPath,
    warning,
  };
}
