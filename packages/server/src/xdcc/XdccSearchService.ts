import type { SearchResult } from "@webircchat/shared";
import { DB } from "../db";
const api = "https://api.nibl.co.uk/nibl/";
async function get(url: string) {
  const response = await fetch(url, { signal: AbortSignal.timeout(8000) });
  if (!response.ok) throw Error("HTTP " + response.status);
  const data = (await response.json()) as any;
  return data.content ?? data;
}
export class XdccSearchService {
  private bots = new Map<number, string>();
  private expires = 0;
  constructor(private db: DB) {}
  private async nibl(q: string): Promise<SearchResult[]> {
    if (Date.now() > this.expires) {
      const bots = await get(api + "bots");
      this.bots = new Map(bots.map((b: any) => [Number(b.id), b.name]));
      this.expires = Date.now() + 3600000;
    }
    const data = await get(api + "search?query=" + encodeURIComponent(q));
    return data
      .map((r: any) => ({
        source: "nibl",
        host: "irc.rizon.net",
        channel: "#nibl",
        bot: this.bots.get(Number(r.botId)) || r.botName,
        packNumber: Number(r.number ?? r.packNumber),
        filename: r.name ?? r.filename,
        size: r.size,
        sizeBytes: Number(r.sizekbits) * 1024 || undefined,
      }))
      .filter((r: SearchResult) => r.bot && r.packNumber);
  }
  private async sunxdcc(q: string): Promise<SearchResult[]> {
    const data = await get(
      "https://sunxdcc.com/deliver.php?sterm=" + encodeURIComponent(q),
    );
    return data.fname.map((filename: string, i: number) => ({
      source: "sunxdcc",
      filename,
      host: data.network[i],
      channel: data.channel[i],
      bot: data.bot?.[i] ?? data.botrec[i],
      packNumber: parseInt(String(data.packnum[i]).replace("#", "")),
      size: data.fsize[i],
    }));
  }
  async search(q: string, source: "local" | "nibl" | "sunxdcc" | "all") {
    const warnings: string[] = [];
    const sources = {
      local: () => this.db.search(q),
      nibl: () => this.nibl(q),
      sunxdcc: () => this.sunxdcc(q),
    };
    const groups = await Promise.all(
      Object.entries(sources)
        .filter(([k]) => source === "all" || k === source)
        .map(async ([k, run]) => {
          try {
            return await run();
          } catch (e) {
            warnings.push(k + ": " + String(e));
            return [];
          }
        }),
    );
    return { results: groups.flat(), warnings };
  }
}
