import { DB } from "../db";
import type { IrcManager } from "../irc/IrcManager";

export class XdccSearchService {
  constructor(
    private db: DB,
    private irc?: Pick<IrcManager, "isBotPresent">,
  ) {}
  async search(q: string) {
    const all = this.db.search(q);
    const results = this.irc
      ? all.filter((r) => !r.networkId || this.irc!.isBotPresent(r.networkId, r.bot, r.channel))
      : all;
    return {
      results,
      warnings: [] as string[],
      totalIndexed: this.db.packCount(),
    };
  }
}
