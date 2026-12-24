-- Only a new file accepts this directly. allowShrinking converts older ones.
PRAGMA auto_vacuum = INCREMENTAL;
PRAGMA journal_mode = WAL;
PRAGMA journal_size_limit = 16777216;
PRAGMA foreign_keys = ON;
PRAGMA synchronous = NORMAL;
PRAGMA temp_store = MEMORY;
PRAGMA cache_size = -16000;
PRAGMA busy_timeout = 5000;
CREATE TABLE IF NOT EXISTS alerts(id TEXT PRIMARY KEY,key TEXT,category TEXT,networkId TEXT,networkName TEXT,target TEXT,title TEXT,message TEXT,status TEXT,resolutionNote TEXT,count INTEGER,createdAt INTEGER,updatedAt INTEGER,resolvedAt INTEGER);
CREATE TABLE IF NOT EXISTS networks(id TEXT PRIMARY KEY,name,host,port INTEGER,tls,rejectUnauthorized,nick,altNick,username,realname,password,saslEnabled INTEGER DEFAULT 0,saslUseNickServ INTEGER DEFAULT 0,saslUsername,saslPassword,autoJoin,performCommands,autoConnect,createdAt);
CREATE TABLE IF NOT EXISTS messages(id INTEGER PRIMARY KEY AUTOINCREMENT,networkId REFERENCES networks ON DELETE CASCADE,target TEXT COLLATE NOCASE,type,fromNick,text,timestamp,isMention,detectedPacks,isAnnounce INTEGER NOT NULL DEFAULT 0,isSearchReply INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS history ON messages(networkId,target,id);
CREATE TABLE IF NOT EXISTS xdcc_transfers(id TEXT PRIMARY KEY,networkId REFERENCES networks ON DELETE CASCADE,channel,bot,packNumber,filename,totalBytes,receivedBytes,status,mode,queuePosition,statusMessage,error,localPath,incompletePath,speedBps,etaSeconds,retries,createdAt,updatedAt,completedAt,autoResume INTEGER DEFAULT 0);
CREATE TABLE IF NOT EXISTS channel_packs(id INTEGER PRIMARY KEY,networkId REFERENCES networks ON DELETE CASCADE,channel,bot TEXT COLLATE NOCASE,packNumber,filename,sizeText,sizeBytes,updatedAt,UNIQUE(networkId,bot,packNumber));
CREATE TABLE IF NOT EXISTS left_channels(networkId REFERENCES networks ON DELETE CASCADE,channel TEXT,leftAt INTEGER,PRIMARY KEY(networkId,channel));
CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY,value TEXT);
