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
