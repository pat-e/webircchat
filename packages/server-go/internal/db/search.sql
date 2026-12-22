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
CREATE INDEX IF NOT EXISTS recent_packs ON channel_packs(updatedAt DESC);
INSERT INTO pack_search(pack_search) VALUES('rebuild');
