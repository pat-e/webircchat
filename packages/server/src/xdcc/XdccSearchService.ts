import { DB } from "../db";

export class XdccSearchService {
  constructor(private db: DB) {}
  async search(q: string) {
    return { results: this.db.search(q), warnings: [] as string[] };
  }
}
