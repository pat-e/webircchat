import { execFile } from "node:child_process";
import { randomUUID } from "node:crypto";
import {
  constants as fsConstants,
  existsSync,
  mkdirSync,
  readFileSync,
  renameSync,
  writeFileSync,
} from "node:fs";
import {
  access,
  cp,
  lstat,
  mkdir,
  readdir,
  readlink,
  realpath,
  rename,
  rm,
  stat,
} from "node:fs/promises";
import { basename, dirname, extname, isAbsolute, join, relative, resolve } from "node:path";

export const EXTRACT_PASSWORDS_FILE = "extract-passwords.txt";
export const EXTRACT_PASSWORDS_HEADER = `# Archive passwords for auto-extract (one password per line).
# Blank lines and lines starting with # are ignored.
# Edit this file directly or in Settings -> Downloads (no restart needed).
`;

export function parseExtractPasswords(text: string): string[] {
  const seen = new Set<string>();
  const list: string[] = [];
  for (const raw of text.split(/\r?\n/)) {
    const trimmed = raw.trim();
    if (!trimmed || trimmed.startsWith("#")) continue;
    if (!seen.has(raw)) {
      seen.add(raw);
      list.push(raw);
    }
  }
  return list;
}

export function seedExtractPasswords(configDir: string): string {
  const filePath = join(configDir, EXTRACT_PASSWORDS_FILE);
  if (!existsSync(filePath)) {
    mkdirSync(configDir, { recursive: true });
    writeFileSync(filePath, EXTRACT_PASSWORDS_HEADER, "utf8");
  }
  return filePath;
}

export function readExtractPasswordsFile(configDir: string): {
  content: string;
  count: number;
  path: string;
} {
  const filePath = join(configDir, EXTRACT_PASSWORDS_FILE);
  let content = EXTRACT_PASSWORDS_HEADER;
  try {
    content = readFileSync(filePath, "utf8");
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
  }
  return {
    content,
    count: parseExtractPasswords(content).length,
    path: filePath,
  };
}

export function saveExtractPasswordsFile(
  configDir: string,
  content: string,
): { content: string; count: number; path: string } {
  mkdirSync(configDir, { recursive: true });
  const filePath = join(configDir, EXTRACT_PASSWORDS_FILE);
  const normalized = content.replace(/\r\n/g, "\n").replace(/\r/g, "\n");
  const finalContent =
    normalized.length > 0 && !normalized.endsWith("\n")
      ? normalized + "\n"
      : normalized;
  const tmp = join(configDir, `.${EXTRACT_PASSWORDS_FILE}.tmp`);
  writeFileSync(tmp, finalContent, "utf8");
  renameSync(tmp, filePath);
  return {
    content: finalContent,
    count: parseExtractPasswords(finalContent).length,
    path: filePath,
  };
}

export function loadExtractPasswords(configDir?: string): string[] {
  if (!configDir) return [];
  try {
    const text = readFileSync(join(configDir, EXTRACT_PASSWORDS_FILE), "utf8");
    return parseExtractPasswords(text);
  } catch {
    return [];
  }
}

export interface ExtractOptions {
  deleteSource: boolean;
  stagingDir?: string;
  passwords?: string[];
  onProgress?: (message: string) => void;
  signal?: AbortSignal;
}

export interface ExtractResult {
  outputPath: string;
  isDirectory: boolean;
  sourceDeleted: boolean;
  usedPassword: boolean;
}

class PasswordRequiredError extends Error {
  constructor(message = "Archive is password-protected") {
    super(message);
    this.name = "PasswordRequiredError";
  }
}

const TAR_RE = /\.(?:tar(?:\.(?:gz|bz2|xz|zst))?|tgz|tbz2|txz|tzst)$/i;
const ZIP_RE = /\.zip$/i;
const SEVEN_Z_RE = /\.7z$/i;
const RAR_RE = /\.rar$/i;
const NON_FIRST_PART_RAR_RE = /\.part0*(?:[2-9]|[1-9]\d+)\.rar$/i;
const FIRST_PART_RAR_RE = /\.part0*1\.rar$/i;
const PASSWORD_ERR_RE =
  /password|encrypted|wrong password|incorrect password|cannot open encrypted|checksum error in the encrypted/i;

export function isPrimaryRar(filename: string): boolean {
  const name = basename(filename);
  return RAR_RE.test(name) && !NON_FIRST_PART_RAR_RE.test(name);
}

export function isSupportedArchive(filePath: string): boolean {
  const name = basename(filePath);
  return TAR_RE.test(name) || ZIP_RE.test(name) || SEVEN_Z_RE.test(name) || isPrimaryRar(name);
}

export function archiveStem(filename: string): string {
  const name = basename(filename);
  const stripped = name
    .replace(/\.tar\.(?:gz|bz2|xz|zst)$/i, "")
    .replace(/\.part\d+\.rar$/i, "")
    .replace(/\.(?:tar|tgz|tbz2|txz|tzst|zip|7z|rar)$/i, "");
  return stripped || "extracted";
}

export function validateEntries(entries: string[]): void {
  for (const raw of entries) {
    const entry = raw.trim();
    if (!entry) continue;
    if (
      entry.startsWith("/") ||
      entry.startsWith("\\") ||
      /^[A-Za-z]:/.test(entry) ||
      /(^|[\\/])\.\.([\\/]|$)/.test(entry)
    ) {
      throw new Error(`Unsafe archive path rejected: ${entry}`);
    }
  }
}

function runCommand(
  cmd: string,
  args: string[],
  signal?: AbortSignal,
): Promise<{ stdout: string; stderr: string }> {
  return new Promise((resolvePromise, reject) => {
    const child = execFile(
      cmd,
      args,
      { maxBuffer: 32 * 1024 * 1024, signal },
      (err, stdout, stderr) => {
        if (err) {
          const code = (err as NodeJS.ErrnoException).code;
          if (code === "ENOENT") {
            const missing = new Error(`${cmd} is not installed`) as NodeJS.ErrnoException;
            missing.code = "ENOENT";
            reject(missing);
            return;
          }
          if (code === "ABORT_ERR" || signal?.aborted) {
            reject(new Error("Extraction aborted"));
            return;
          }
          const detail = (stderr || stdout || err.message || "").trim();
          if (PASSWORD_ERR_RE.test(detail) || (cmd === "unzip" && (err as { code?: unknown }).code === 82)) {
            reject(new PasswordRequiredError());
            return;
          }
          const firstLine = detail.split(/\r?\n/).find((l) => l.trim()) || err.message;
          reject(new Error(`${cmd} failed: ${firstLine.slice(0, 200)}`));
          return;
        }
        resolvePromise({ stdout: String(stdout), stderr: String(stderr) });
      },
    );
    child.stdin?.end();
  });
}

function parse7zPaths(stdout: string): string[] {
  const entries: string[] = [];
  let inList = false;
  for (const line of stdout.split(/\r?\n/)) {
    if (!inList) {
      if (line.startsWith("----------")) inList = true;
      continue;
    }
    if (line.startsWith("Path = ")) entries.push(line.slice(7));
  }
  return entries;
}

async function run7zExtract(
  archivePath: string,
  destDir: string,
  password: string,
  signal?: AbortSignal,
): Promise<void> {
  const pArg = password ? `-p${password}` : "-p";
  const { stdout } = await runCommand("7z", ["l", "-slt", pArg, archivePath], signal);
  validateEntries(parse7zPaths(stdout));
  await runCommand("7z", ["x", "-y", "-bd", pArg, `-o${destDir}`, archivePath], signal);
}

async function extractSingleWithPassword(
  archivePath: string,
  destDir: string,
  password: string,
  signal?: AbortSignal,
): Promise<void> {
  const name = basename(archivePath);
  if (TAR_RE.test(name)) {
    const { stdout } = await runCommand("tar", ["-tf", archivePath], signal);
    validateEntries(stdout.split(/\r?\n/));
    await runCommand(
      "tar",
      ["-xf", archivePath, "--no-same-owner", "-C", destDir],
      signal,
    );
    return;
  }
  if (ZIP_RE.test(name)) {
    try {
      const { stdout } = await runCommand("unzip", ["-Z1", archivePath], signal);
      validateEntries(stdout.split(/\r?\n/));
      await runCommand("unzip", ["-o", "-q", "-P", password, archivePath, "-d", destDir], signal);
      return;
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code === "ENOENT") {
        await run7zExtract(archivePath, destDir, password, signal);
        return;
      }
      throw e;
    }
  }
  if (SEVEN_Z_RE.test(name)) {
    await run7zExtract(archivePath, destDir, password, signal);
    return;
  }
  if (isPrimaryRar(name)) {
    const pArg = password ? `-p${password}` : "-p-";
    try {
      const { stdout } = await runCommand("unrar", ["lb", pArg, archivePath], signal);
      validateEntries(stdout.split(/\r?\n/));
      await runCommand(
        "unrar",
        ["x", "-o+", "-y", "-inul", pArg, archivePath, destDir + "/"],
        signal,
      );
      return;
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code === "ENOENT") {
        await run7zExtract(archivePath, destDir, password, signal);
        return;
      }
      throw e;
    }
  }
  throw new Error(`Unsupported archive format: ${name}`);
}

async function emptyDir(dir: string): Promise<void> {
  const entries = await readdir(dir);
  await Promise.all(
    entries.map((entry) => rm(join(dir, entry), { recursive: true, force: true })),
  );
}

async function extractWithPasswords(
  archivePath: string,
  destDir: string,
  passwords: string[],
  onProgress?: (msg: string) => void,
  signal?: AbortSignal,
): Promise<{ usedPassword: boolean }> {
  try {
    await extractSingleWithPassword(archivePath, destDir, "", signal);
    return { usedPassword: false };
  } catch (err) {
    if (!(err instanceof PasswordRequiredError)) throw err;
  }
  if (!passwords.length) {
    throw new Error(
      `Archive is password-protected (add passwords to /config/${EXTRACT_PASSWORDS_FILE})`,
    );
  }
  onProgress?.(`Trying ${passwords.length} saved password${passwords.length === 1 ? "" : "s"}…`);
  for (const pw of passwords) {
    if (signal?.aborted) throw new Error("Extraction aborted");
    const attemptDir = join(dirname(destDir), `.pw-try-${randomUUID()}`);
    await mkdir(attemptDir, { recursive: true });
    try {
      await extractSingleWithPassword(archivePath, attemptDir, pw, signal);
      // Success — move extracted contents into destDir
      const items = await readdir(attemptDir);
      for (const item of items) {
        await movePath(join(attemptDir, item), join(destDir, item));
      }
      await rm(attemptDir, { recursive: true, force: true });
      return { usedPassword: true };
    } catch (err) {
      await rm(attemptDir, { recursive: true, force: true }).catch(() => {});
      if (err instanceof PasswordRequiredError) continue;
      throw err;
    }
  }
  await emptyDir(destDir).catch(() => {});
  throw new Error(
    `Archive is password-protected (tried ${passwords.length} saved password${passwords.length === 1 ? "" : "s"})`,
  );
}

async function stripUnsafeSymlinks(rootDir: string): Promise<void> {
  const realRoot = await realpath(rootDir);
  const walk = async (dir: string): Promise<void> => {
    const entries = await readdir(dir, { withFileTypes: true });
    for (const entry of entries) {
      const full = join(dir, entry.name);
      const info = await lstat(full);
      if (info.isSymbolicLink()) {
        const link = await readlink(full);
        const resolved = isAbsolute(link)
          ? resolve(link)
          : resolve(dirname(full), link);
        const rel = relative(realRoot, resolved);
        if (rel.startsWith("..") || isAbsolute(rel)) {
          await rm(full, { force: true });
        }
      } else if (info.isDirectory()) {
        await walk(full);
      }
    }
  };
  await walk(rootDir);
}

async function findPrimaryRars(dir: string, depth = 0): Promise<string[]> {
  if (depth > 2) return [];
  const found: string[] = [];
  const entries = await readdir(dir, { withFileTypes: true });
  for (const entry of entries) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      found.push(...(await findPrimaryRars(full, depth + 1)));
    } else if (entry.isFile() && isPrimaryRar(entry.name)) {
      found.push(full);
    }
  }
  return found;
}

export async function deleteRarVolumes(rarPath: string): Promise<void> {
  const dir = dirname(rarPath);
  const name = basename(rarPath);
  const files = await readdir(dir);
  const lower = name.toLowerCase();
  if (FIRST_PART_RAR_RE.test(lower)) {
    const prefix = lower.replace(/\.part0*1\.rar$/, "");
    for (const f of files) {
      const fl = f.toLowerCase();
      if (fl.startsWith(prefix + ".part") && fl.endsWith(".rar")) {
        await rm(join(dir, f), { force: true });
      }
    }
    return;
  }
  const stem = lower.replace(/\.rar$/, "");
  for (const f of files) {
    const fl = f.toLowerCase();
    if (
      fl === lower ||
      (fl.startsWith(stem + ".") && /\.[rs]\d{2,}$/.test(fl))
    ) {
      await rm(join(dir, f), { force: true });
    }
  }
}

async function pathExists(p: string): Promise<boolean> {
  try {
    await access(p, fsConstants.F_OK);
    return true;
  } catch {
    return false;
  }
}

async function uniqueDestPath(dir: string, desiredName: string, isDir: boolean): Promise<string> {
  const safe = desiredName.replace(/[\\/]/g, "_") || "extracted";
  const ext = isDir ? "" : extname(safe);
  const base = isDir ? safe : safe.slice(0, safe.length - ext.length);
  for (let i = 0; i < 1000; i++) {
    const candidate = join(dir, i ? `${base} (${i})${ext}` : safe);
    if (!(await pathExists(candidate))) return candidate;
  }
  return join(dir, `${base}-${Date.now()}${ext}`);
}

export async function movePath(src: string, dest: string): Promise<void> {
  try {
    await rename(src, dest);
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== "EXDEV") throw err;
    await cp(src, dest, { recursive: true });
    await rm(src, { recursive: true, force: true });
  }
}

export async function extractArchive(
  archivePath: string,
  downloadDir: string,
  options: ExtractOptions,
): Promise<ExtractResult> {
  if (!isSupportedArchive(archivePath)) {
    throw new Error(`Unsupported archive: ${basename(archivePath)}`);
  }
  const stagingRoot = options.stagingDir || downloadDir;
  await Promise.all([
    mkdir(stagingRoot, { recursive: true }),
    mkdir(downloadDir, { recursive: true }),
  ]);
  const staging = join(stagingRoot, `.extract-${randomUUID()}`);
  await mkdir(staging, { recursive: true });
  const passwords = options.passwords ?? [];
  let usedPassword = false;
  try {
    options.onProgress?.(`Extracting ${basename(archivePath)}…`);
    const pass1 = await extractWithPasswords(
      archivePath,
      staging,
      passwords,
      options.onProgress,
      options.signal,
    );
    usedPassword ||= pass1.usedPassword;
    await stripUnsafeSymlinks(staging);

    // Pass 2: Handle common XDCC scene pattern (nested multi-part RAR inside a .tar/.zip/.7z)
    if (!RAR_RE.test(basename(archivePath))) {
      const innerRars = await findPrimaryRars(staging);
      for (const rar of innerRars) {
        options.onProgress?.(`Extracting nested ${basename(rar)}…`);
        const pass2 = await extractWithPasswords(
          rar,
          dirname(rar),
          passwords,
          options.onProgress,
          options.signal,
        );
        usedPassword ||= pass2.usedPassword;
        await stripUnsafeSymlinks(staging);
        if (options.deleteSource) {
          await deleteRarVolumes(rar);
        }
      }
    }

    const topEntries = await readdir(staging);
    if (topEntries.length === 0) {
      throw new Error("Archive contained no files");
    }

    let outputPath: string;
    let isDirectory: boolean;
    if (topEntries.length === 1) {
      const singleSrc = join(staging, topEntries[0]);
      const info = await stat(singleSrc);
      isDirectory = info.isDirectory();
      outputPath = await uniqueDestPath(downloadDir, topEntries[0], isDirectory);
      await movePath(singleSrc, outputPath);
      await rm(staging, { recursive: true, force: true });
    } else {
      isDirectory = true;
      outputPath = await uniqueDestPath(
        downloadDir,
        archiveStem(basename(archivePath)),
        true,
      );
      await movePath(staging, outputPath);
    }

    let sourceDeleted = false;
    if (options.deleteSource) {
      if (isPrimaryRar(basename(archivePath))) {
        await deleteRarVolumes(archivePath);
      } else {
        await rm(archivePath, { force: true });
      }
      sourceDeleted = true;
    }

    return { outputPath, isDirectory, sourceDeleted, usedPassword };
  } catch (err) {
    await rm(staging, { recursive: true, force: true }).catch(() => {});
    throw err;
  }
}
