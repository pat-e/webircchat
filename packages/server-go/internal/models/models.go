// Package models defines the JSON contract shared with the React client.
package models

const Status = "*status"

type NetworkPreset struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Host               string   `json:"host"`
	Port               int      `json:"port"`
	TLS                bool     `json:"tls"`
	RejectUnauthorized *bool    `json:"rejectUnauthorized,omitempty"`
	Language           string   `json:"language,omitempty"`
	AutoJoin           []string `json:"autoJoin,omitempty"`
	BuiltIn            bool     `json:"builtIn"`
}

type PublicNetwork struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Host               string   `json:"host"`
	Port               int      `json:"port"`
	TLS                bool     `json:"tls"`
	RejectUnauthorized bool     `json:"rejectUnauthorized"`
	Nick               string   `json:"nick"`
	AltNick            string   `json:"altNick"`
	Username           string   `json:"username"`
	Realname           string   `json:"realname"`
	SASLEnabled        bool     `json:"saslEnabled"`
	SASLUseNickServ    bool     `json:"saslUseNickServ"`
	SASLUsername       string   `json:"saslUsername"`
	AutoJoin           []string `json:"autoJoin"`
	AutoConnect        bool     `json:"autoConnect"`
	CreatedAt          int64    `json:"createdAt"`
}

type Network struct {
	PublicNetwork
	Password        string   `json:"password"`
	SASLPassword    string   `json:"saslPassword"`
	PerformCommands []string `json:"performCommands"`
}

type Pack struct {
	Bot        string `json:"bot"`
	PackNumber int    `json:"packNumber"`
	Size       string `json:"size,omitempty"`
	Filename   string `json:"filename,omitempty"`
	SSL        bool   `json:"ssl,omitempty"`
}

type HistoryFilter struct {
	HideAnnounces bool
	HideEvents    bool
	// HideFiltered hides messages that match custom-filters.txt.
	HideFiltered bool
}

type Message struct {
	ID            int64  `json:"id"`
	NetworkID     string `json:"networkId"`
	Target        string `json:"target"`
	Type          string `json:"type"`
	FromNick      string `json:"fromNick"`
	Text          string `json:"text"`
	Timestamp     int64  `json:"timestamp"`
	IsMention     bool   `json:"isMention"`
	IsSearchReply bool   `json:"isSearchReply,omitempty"`
	DetectedPacks []Pack `json:"detectedPacks"`
	// RawText holds an unmasked NickServ message for the in-memory debug view.
	// It is never stored or serialized.
	RawText string `json:"-"`
	// IsAnnounce marks XDCC bot announces, which have their own history limit.
	IsAnnounce bool `json:"-"`
	// IsFiltered marks channel messages that matched custom-filters.txt when they
	// arrived. Like announces, they are never written to disk.
	IsFiltered bool `json:"-"`
	// UnreadSeq identifies a message that was counted as unread until it has an
	// ID. It is never stored.
	UnreadSeq int64 `json:"-"`
	// Silent notices stay in history without reopening a completed bot PM.
	Silent bool `json:"-"`
}

func (m Message) IsChannelEvent() bool {
	switch m.Type {
	case "join", "part", "quit", "nick":
		return true
	}
	return false
}

type User struct {
	Nick   string   `json:"nick"`
	Modes  []string `json:"modes"`
	Prefix string   `json:"prefix"`
}

type BufferState struct {
	Target         string `json:"target"`
	Topic          string `json:"topic"`
	Users          []User `json:"users"`
	Unread         int    `json:"unread"`
	AnnounceUnread int    `json:"announceUnread"`
	// FilteredUnread counts custom-filtered messages that are not announces.
	FilteredUnread int `json:"filteredUnread"`
	// FilteredAnnounceUnread is the part of AnnounceUnread that custom filters
	// hide even while announces are shown.
	FilteredAnnounceUnread int  `json:"filteredAnnounceUnread"`
	Mentions               int  `json:"mentions"`
	Joined                 bool `json:"joined"`
}

type NetworkState struct {
	NetworkID   string        `json:"networkId"`
	Status      string        `json:"status"`
	Nick        string        `json:"nick"`
	Identified  bool          `json:"identified,omitempty"`
	ConnectedAt int64         `json:"connectedAt,omitempty"`
	NickSince   int64         `json:"nickSince,omitempty"`
	Buffers     []BufferState `json:"buffers"`
}

type Transfer struct {
	ID             string   `json:"id"`
	NetworkID      string   `json:"networkId"`
	Channel        string   `json:"channel"`
	Bot            string   `json:"bot"`
	PackNumber     int      `json:"packNumber"`
	Filename       string   `json:"filename"`
	TotalBytes     *int64   `json:"totalBytes"`
	ReceivedBytes  int64    `json:"receivedBytes"`
	AutoResume     bool     `json:"autoResume"`
	Status         string   `json:"status"`
	Mode           *string  `json:"mode"`
	QueuePosition  *int     `json:"queuePosition"`
	StatusMessage  string   `json:"statusMessage"`
	Error          *string  `json:"error"`
	LocalPath      *string  `json:"localPath"`
	IncompletePath *string  `json:"incompletePath"`
	FileComplete   bool     `json:"fileComplete,omitempty"` // The whole file is at IncompletePath and only has to be moved.
	SpeedBps       float64  `json:"speedBps"`
	ETASeconds     *float64 `json:"etaSeconds"`
	Retries        int      `json:"retries"`
	PlainFallback  bool     `json:"plainFallback,omitempty"`
	CreatedAt      int64    `json:"createdAt"`
	UpdatedAt      int64    `json:"updatedAt"`
	CompletedAt    *int64   `json:"completedAt"`
}

type SettingsFields struct {
	MaxConcurrentDownloads       int     `json:"maxConcurrentDownloads"`
	MaxPerBot                    int     `json:"maxPerBot"`
	AutoAcceptPolicy             string  `json:"autoAcceptPolicy"`
	SpeedLimitKBps               float64 `json:"speedLimitKBps"`
	AutoExtract                  bool    `json:"autoExtract"`
	DeleteArchiveAfterExtract    bool    `json:"deleteArchiveAfterExtract"`
	PreferSSLDcc                 bool    `json:"preferSslDcc"`
	PassiveDccEnabled            bool    `json:"passiveDccEnabled"`
	PassivePortMin               int     `json:"passivePortMin"`
	PassivePortMax               int     `json:"passivePortMax"`
	PublicIP                     string  `json:"publicIp"`
	RetryCount                   int     `json:"retryCount"`
	RequestTimeoutSec            int     `json:"requestTimeoutSec"`
	DefaultNick                  string  `json:"defaultNick"`
	DefaultAltNick               string  `json:"defaultAltNick"`
	DefaultUsername              string  `json:"defaultUsername"`
	DefaultRealname              string  `json:"defaultRealname"`
	CTCPVersion                  string  `json:"ctcpVersion"`
	DefaultNickServEmail         string  `json:"defaultNickServEmail"`
	DebugLogEnabled              bool    `json:"debugLogEnabled"`
	DebugShowPasswords           bool    `json:"debugShowPasswords"`
	ChatlogAutoExportOnClear     bool    `json:"chatlogAutoExportOnClear"`
	ChatlogExcludeAnnounces      bool    `json:"chatlogExcludeAnnounces"`
	ChatlogArchivePruned         bool    `json:"chatlogArchivePruned"`
	ChatRetentionDays            int     `json:"chatRetentionDays"`
	ChatRetentionIncludeArchives bool    `json:"chatRetentionIncludeArchives"`
	PackSnapshotEnabled          bool    `json:"packSnapshotEnabled"`
	// PackSnapshotTime is "HH:MM" in the time zone of the server.
	PackSnapshotTime string `json:"packSnapshotTime"`
	// PackMaxAgeDays removes packs that were not announced for so long. 0 keeps them.
	PackMaxAgeDays int `json:"packMaxAgeDays"`
}

type Settings struct {
	SettingsFields
	DefaultNickServPassword string `json:"defaultNickServPassword"`
}

type PublicSettings struct {
	SettingsFields
	HasDefaultNickServPassword bool `json:"hasDefaultNickServPassword"`
}

func (s Settings) Public() PublicSettings {
	return PublicSettings{s.SettingsFields, s.DefaultNickServPassword != ""}
}

// ChatlogExport has an empty filename and path when there was nothing to write.
type ChatlogExport struct {
	OK           bool   `json:"ok"`
	Filename     string `json:"filename"`
	Path         string `json:"path"`
	MessageCount int    `json:"messageCount"`
}

type ClearResult struct {
	ChatlogExport
	Exported bool `json:"exported"`
}

// ArchiveInfo lists a buffer's archives of pruned messages.
type ArchiveInfo struct {
	HasTxt       bool          `json:"hasTxt"`
	TxtBytes     int64         `json:"txtBytes"`
	DeepArchives []DeepArchive `json:"deepArchives"`
}

// DeepArchive is a rotated gzip archive. Index 1 is the newest.
type DeepArchive struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// ArchivePage holds archived lines in chronological order. Their negative IDs
// sort before all saved messages.
type ArchivePage struct {
	Messages []Message `json:"messages"`
	HasMore  bool      `json:"hasMore"`
	// NextOffset counts the lines from the end of the file to skip next.
	NextOffset int    `json:"nextOffset"`
	TotalLines int    `json:"totalLines"`
	Label      string `json:"label"`
	// Generation changes when a rotation renames the files, which makes the
	// offsets and IDs of earlier pages invalid.
	Generation int64 `json:"generation"`
}

type NickServRequest struct {
	Action             string `json:"action"`
	Password           string `json:"password,omitempty"`
	UseDefaultPassword bool   `json:"useDefaultPassword,omitempty"`
	Email              string `json:"email,omitempty"`
	Code               string `json:"code,omitempty"`
	RawCommand         string `json:"rawCommand,omitempty"`
	SavePerform        *bool  `json:"savePerform,omitempty"`
	SaveAsDefault      bool   `json:"saveAsDefault,omitempty"`
}

type PendingDccOffer struct {
	ID         string `json:"id"`
	NetworkID  string `json:"networkId"`
	Bot        string `json:"bot"`
	Filename   string `json:"filename"`
	Port       int    `json:"port"`
	IP         string `json:"ip"`
	TotalBytes *int64 `json:"totalBytes"`
	Token      string `json:"token,omitempty"`
	SSL        bool   `json:"ssl,omitempty"`
	ExpiresAt  int64  `json:"expiresAt"`
}

// SearchResult has explicit nulls for unknown sizes.
type SearchResult struct {
	Bot        string  `json:"bot"`
	PackNumber int     `json:"packNumber"`
	Filename   string  `json:"filename"`
	Size       *string `json:"size"`
	Source     string  `json:"source"`
	Host       string  `json:"host"`
	NetworkID  string  `json:"networkId,omitempty"`
	Channel    string  `json:"channel"`
	SizeBytes  *int64  `json:"sizeBytes"`
	UpdatedAt  int64   `json:"updatedAt,omitempty"` // in milliseconds
}

type ChannelRequestRule struct {
	ID               string `json:"id"`
	Host             string `json:"host,omitempty"`
	AnnounceChannel  string `json:"announceChannel"`
	RequestChannel   string `json:"requestChannel"`
	CommandPrefix    string `json:"commandPrefix"`
	SSLCommandPrefix string `json:"sslCommandPrefix,omitempty"`
	Note             string `json:"note"`
}

type Alert struct {
	ID             string  `json:"id"`
	Key            string  `json:"key"`
	Category       string  `json:"category"`
	NetworkID      *string `json:"networkId"`
	NetworkName    string  `json:"networkName"`
	Target         string  `json:"target"`
	Title          string  `json:"title"`
	Message        string  `json:"message"`
	Status         string  `json:"status"`
	ResolutionNote *string `json:"resolutionNote"`
	Count          int     `json:"count"`
	CreatedAt      int64   `json:"createdAt"`
	UpdatedAt      int64   `json:"updatedAt"`
	ResolvedAt     *int64  `json:"resolvedAt"`
}

type MutePreset string

type MuteEntry struct {
	Until  *int64     `json:"until" yaml:"until"`
	Preset MutePreset `json:"preset" yaml:"preset"`
}

type UiPrefs struct {
	Monospace           bool                 `json:"monospace" yaml:"monospace"`
	ShowEvents          bool                 `json:"showEvents" yaml:"showEvents"`
	HideAnnounces       bool                 `json:"hideAnnounces" yaml:"hideAnnounces"`
	HideCustomFilters   bool                 `json:"hideCustomFilters" yaml:"hideCustomFilters"`
	AutoScroll          bool                 `json:"autoScroll" yaml:"autoScroll"`
	StreamerMode        bool                 `json:"streamerMode" yaml:"streamerMode"`
	OnboardingDismissed bool                 `json:"onboardingDismissed" yaml:"onboardingDismissed"`
	UserListOpen        bool                 `json:"userListOpen" yaml:"userListOpen"`
	NetworkSort         string               `json:"networkSort" yaml:"networkSort"`
	NetworkOrder        []string             `json:"networkOrder" yaml:"networkOrder"`
	Muted               map[string]MuteEntry `json:"muted" yaml:"muted"`
	KeepUnread          []string             `json:"keepUnread" yaml:"keepUnread"`
	Hidden              []string             `json:"hidden" yaml:"hidden"`
}

// CustomFilters is the verbatim content of custom-filters.txt and the number of
// active rules in it.
type CustomFilters struct {
	Content string `json:"content"`
	Count   int    `json:"count"`
}

type State struct {
	RequestRules       []ChannelRequestRule `json:"requestRules"`
	Alerts             []Alert              `json:"alerts"`
	Networks           []PublicNetwork      `json:"networks"`
	States             []NetworkState       `json:"states"`
	Transfers          []Transfer           `json:"transfers"`
	Offers             []PendingDccOffer    `json:"offers"`
	Settings           PublicSettings       `json:"settings"`
	UiPrefs            UiPrefs              `json:"uiPrefs"`
	CustomFilters      CustomFilters        `json:"customFilters"`
	UiPrefsInitialized bool                 `json:"uiPrefsInitialized"`
}

type ChannelListItem struct {
	Channel string `json:"channel"`
	Users   int    `json:"users"`
	Topic   string `json:"topic"`
}

type ServerEvent struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// Push broadcasts an event to every connected client. It serializes data before
// returning and never blocks on a client, so callers may hold their own locks.
type Push func(kind string, data any)
