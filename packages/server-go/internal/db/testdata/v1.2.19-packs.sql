-- The pack tables of v1.2.19, which the first start of a later version moves
-- into packs.bin.gz.
CREATE TABLE channel_packs(id INTEGER PRIMARY KEY,networkId REFERENCES networks ON DELETE CASCADE,channel,bot TEXT COLLATE NOCASE,packNumber,filename,sizeText,sizeBytes,updatedAt,UNIQUE(networkId,bot,packNumber));
CREATE INDEX channel_packs_updated ON channel_packs(updatedAt DESC);
CREATE INDEX channel_packs_channel_updated ON channel_packs(channel, updatedAt DESC);
CREATE INDEX channel_packs_facets ON channel_packs(channel, networkId, bot);
CREATE INDEX channel_packs_bot_updated ON channel_packs(bot, updatedAt DESC);
-- Trigram index over channel_packs. It stores no copy of the text, and the
-- triggers also cover network cascades. The WHEN clause skips index writes for
-- repeated announcements, which only refresh updatedAt.
CREATE VIRTUAL TABLE pack_search USING fts5(filename, bot, channel, content='channel_packs', content_rowid='id', tokenize='trigram', columnsize=0);
CREATE TRIGGER pack_search_insert AFTER INSERT ON channel_packs BEGIN
 INSERT INTO pack_search(rowid,filename,bot,channel) VALUES(new.id,new.filename,new.bot,new.channel);
END;
CREATE TRIGGER pack_search_delete AFTER DELETE ON channel_packs BEGIN
 INSERT INTO pack_search(pack_search,rowid,filename,bot,channel) VALUES('delete',old.id,old.filename,old.bot,old.channel);
END;
CREATE TRIGGER pack_search_update AFTER UPDATE ON channel_packs
WHEN old.id IS NOT new.id OR old.filename IS NOT new.filename OR old.bot IS NOT new.bot COLLATE BINARY OR old.channel IS NOT new.channel BEGIN
 INSERT INTO pack_search(pack_search,rowid,filename,bot,channel) VALUES('delete',old.id,old.filename,old.bot,old.channel);
 INSERT INTO pack_search(rowid,filename,bot,channel) VALUES(new.id,new.filename,new.bot,new.channel);
END;
INSERT INTO pack_search(pack_search) VALUES('rebuild');
-- One row per network, channel and bot with its number of packs, so that Search
-- can list and count without reading an index of every pack. The triggers also
-- cover network cascades. A bot keeps the spelling of its first pack.
CREATE TABLE pack_facets(networkId TEXT,channel TEXT,bot TEXT COLLATE NOCASE,n INTEGER NOT NULL,PRIMARY KEY(networkId,channel,bot)) WITHOUT ROWID;
-- The order of the columns lets this read the index channel_packs_facets only.
INSERT INTO pack_facets SELECT COALESCE(networkId,''),COALESCE(channel,''),COALESCE(bot,''),COUNT(*) FROM channel_packs WHERE true GROUP BY channel,networkId,bot
 ON CONFLICT DO UPDATE SET n=n+excluded.n;
CREATE TRIGGER pack_facets_insert AFTER INSERT ON channel_packs BEGIN
 INSERT INTO pack_facets VALUES(COALESCE(new.networkId,''),COALESCE(new.channel,''),COALESCE(new.bot,''),1) ON CONFLICT DO UPDATE SET n=n+1;
END;
CREATE TRIGGER pack_facets_delete AFTER DELETE ON channel_packs BEGIN
 UPDATE pack_facets SET n=n-1 WHERE networkId=COALESCE(old.networkId,'') AND channel=COALESCE(old.channel,'') AND bot=COALESCE(old.bot,'');
 DELETE FROM pack_facets WHERE networkId=COALESCE(old.networkId,'') AND channel=COALESCE(old.channel,'') AND bot=COALESCE(old.bot,'') AND n<=0;
END;
CREATE TRIGGER pack_facets_update AFTER UPDATE OF networkId,channel,bot ON channel_packs
WHEN old.networkId IS NOT new.networkId OR old.channel IS NOT new.channel OR old.bot IS NOT new.bot BEGIN
 UPDATE pack_facets SET n=n-1 WHERE networkId=COALESCE(old.networkId,'') AND channel=COALESCE(old.channel,'') AND bot=COALESCE(old.bot,'');
 DELETE FROM pack_facets WHERE networkId=COALESCE(old.networkId,'') AND channel=COALESCE(old.channel,'') AND bot=COALESCE(old.bot,'') AND n<=0;
 INSERT INTO pack_facets VALUES(COALESCE(new.networkId,''),COALESCE(new.channel,''),COALESCE(new.bot,''),1) ON CONFLICT DO UPDATE SET n=n+1;
END;
