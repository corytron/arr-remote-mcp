package sonarr

// Resource shapes of /api/v3 (research note §2–§7). Only the fields the
// tools use are decoded; Sonarr's provider settings (`fields`) never are.

// Statistics is a series' or season's statistics block.
type Statistics struct {
	SeasonCount       int      `json:"seasonCount"`
	EpisodeFileCount  int      `json:"episodeFileCount"`
	EpisodeCount      int      `json:"episodeCount"`
	TotalEpisodeCount int      `json:"totalEpisodeCount"`
	SizeOnDisk        int64    `json:"sizeOnDisk"`
	ReleaseGroups     []string `json:"releaseGroups"`
	PercentOfEpisodes float64  `json:"percentOfEpisodes"`
	PreviousAiring    string   `json:"previousAiring"`
	NextAiring        string   `json:"nextAiring"`
}

// Season is one entry of a series' seasons.
type Season struct {
	SeasonNumber int         `json:"seasonNumber"`
	Monitored    bool        `json:"monitored"`
	Statistics   *Statistics `json:"statistics,omitempty"`
}

// AlternateTitle is one of a series' alternate titles.
type AlternateTitle struct {
	Title string `json:"title"`
}

// Image is a series poster or banner (kept only so a lookup result can be
// posted back to POST /series unchanged).
type Image struct {
	CoverType string `json:"coverType"`
	URL       string `json:"url,omitempty"`
	RemoteURL string `json:"remoteUrl,omitempty"`
}

// Series is a SeriesResource.
type Series struct {
	ID                int              `json:"id"`
	Title             string           `json:"title"`
	SortTitle         string           `json:"sortTitle"`
	Year              int              `json:"year"`
	TvdbID            int              `json:"tvdbId"`
	ImdbID            string           `json:"imdbId,omitempty"`
	TitleSlug         string           `json:"titleSlug,omitempty"`
	Status            string           `json:"status"`
	Ended             bool             `json:"ended"`
	Overview          string           `json:"overview,omitempty"`
	Network           string           `json:"network,omitempty"`
	Monitored         bool             `json:"monitored"`
	MonitorNewItems   string           `json:"monitorNewItems,omitempty"`
	SeriesType        string           `json:"seriesType"`
	SeasonFolder      bool             `json:"seasonFolder"`
	Path              string           `json:"path,omitempty"`
	RootFolderPath    string           `json:"rootFolderPath,omitempty"`
	Folder            string           `json:"folder,omitempty"` // lookup results: the folder name Sonarr would use
	QualityProfileID  int              `json:"qualityProfileId"`
	Tags              []int            `json:"tags"`
	Genres            []string         `json:"genres,omitempty"`
	Added             string           `json:"added,omitempty"`
	FirstAired        string           `json:"firstAired,omitempty"`
	PreviousAiring    string           `json:"previousAiring,omitempty"`
	NextAiring        string           `json:"nextAiring,omitempty"`
	Runtime           int              `json:"runtime,omitempty"`
	AlternateTitles   []AlternateTitle `json:"alternateTitles,omitempty"`
	Images            []Image          `json:"images,omitempty"`
	Seasons           []Season         `json:"seasons"`
	Statistics        *Statistics      `json:"statistics,omitempty"`
	LanguageProfileID int              `json:"languageProfileId,omitempty"`
}

// Episode is an EpisodeResource.
type Episode struct {
	ID            int    `json:"id"`
	SeriesID      int    `json:"seriesId"`
	SeasonNumber  int    `json:"seasonNumber"`
	EpisodeNumber int    `json:"episodeNumber"`
	Title         string `json:"title"`
	AirDateUtc    string `json:"airDateUtc,omitempty"`
	HasFile       bool   `json:"hasFile"`
	Monitored     bool   `json:"monitored"`
	EpisodeFileID int    `json:"episodeFileId"`
}

// Quality is a quality's identity.
type Quality struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source,omitempty"`
	Resolution int    `json:"resolution,omitempty"`
}

// Revision is a quality revision (proper, repack).
type Revision struct {
	Version  int  `json:"version"`
	Real     int  `json:"real"`
	IsRepack bool `json:"isRepack"`
}

// QualityModel is a quality with its revision.
type QualityModel struct {
	Quality  Quality  `json:"quality"`
	Revision Revision `json:"revision"`
}

// Language is a language as Sonarr names it.
type Language struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// CustomFormat names a matched custom format.
type CustomFormat struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// ProfileItem is one node of a quality profile's tree: a quality, or a
// named group of items.
type ProfileItem struct {
	ID      int           `json:"id,omitempty"`
	Name    string        `json:"name,omitempty"`
	Quality *Quality      `json:"quality,omitempty"`
	Items   []ProfileItem `json:"items"`
	Allowed bool          `json:"allowed"`
}

// QualityProfile is a QualityProfileResource.
type QualityProfile struct {
	ID                    int           `json:"id"`
	Name                  string        `json:"name"`
	UpgradeAllowed        bool          `json:"upgradeAllowed"`
	Cutoff                int           `json:"cutoff"`
	Items                 []ProfileItem `json:"items"`
	MinFormatScore        int           `json:"minFormatScore"`
	CutoffFormatScore     int           `json:"cutoffFormatScore"`
	MinUpgradeFormatScore int           `json:"minUpgradeFormatScore"`
}

// QualityDefinition is a QualityDefinitionResource. Sizes are MB per
// minute; a nil max or preferred size means unlimited.
type QualityDefinition struct {
	ID            int      `json:"id"`
	Quality       Quality  `json:"quality"`
	Title         string   `json:"title"`
	Weight        int      `json:"weight"`
	MinSize       float64  `json:"minSize"`
	MaxSize       *float64 `json:"maxSize"`
	PreferredSize *float64 `json:"preferredSize"`
}

// RootFolder is a RootFolderResource.
type RootFolder struct {
	ID              int    `json:"id"`
	Path            string `json:"path"`
	Accessible      bool   `json:"accessible"`
	FreeSpace       int64  `json:"freeSpace"`
	TotalSpace      int64  `json:"totalSpace"`
	UnmappedFolders []struct {
		Name string `json:"name"`
	} `json:"unmappedFolders"`
}

// DiskSpace is one mount from GET /diskspace.
type DiskSpace struct {
	Path       string `json:"path"`
	Label      string `json:"label"`
	FreeSpace  int64  `json:"freeSpace"`
	TotalSpace int64  `json:"totalSpace"`
}

// Health is one health check message.
type Health struct {
	Source  string `json:"source"`
	Type    string `json:"type"`
	Message string `json:"message"`
	WikiURL string `json:"wikiUrl"`
}

// Provider is a download client, indexer, import list or notification,
// without its settings.
type Provider struct {
	ID                      int    `json:"id"`
	Name                    string `json:"name"`
	Implementation          string `json:"implementation"`
	ImplementationName      string `json:"implementationName"`
	Protocol                string `json:"protocol,omitempty"`
	Enable                  *bool  `json:"enable,omitempty"`                  // download clients
	EnableRss               *bool  `json:"enableRss,omitempty"`               // indexers
	EnableAutomaticSearch   *bool  `json:"enableAutomaticSearch,omitempty"`   // indexers
	EnableInteractiveSearch *bool  `json:"enableInteractiveSearch,omitempty"` // indexers
	EnableAutomaticAdd      *bool  `json:"enableAutomaticAdd,omitempty"`      // import lists
	Priority                int    `json:"priority,omitempty"`
}

// StatusMessage is one of a queue item's status messages.
type StatusMessage struct {
	Title    string   `json:"title"`
	Messages []string `json:"messages"`
}

// QueueItem is a QueueResource.
type QueueItem struct {
	ID                      int             `json:"id"`
	DownloadID              string          `json:"downloadId"`
	Title                   string          `json:"title"`
	SeriesID                *int            `json:"seriesId"`
	EpisodeID               *int            `json:"episodeId"`
	SeasonNumber            *int            `json:"seasonNumber"`
	Series                  *QueueSeries    `json:"series"`
	Episode                 *Episode        `json:"episode"`
	Quality                 *QualityModel   `json:"quality"`
	Languages               []Language      `json:"languages"`
	CustomFormatScore       int             `json:"customFormatScore"`
	Size                    float64         `json:"size"`
	Sizeleft                float64         `json:"sizeleft"`
	Status                  string          `json:"status"`
	TrackedDownloadStatus   string          `json:"trackedDownloadStatus"`
	TrackedDownloadState    string          `json:"trackedDownloadState"`
	StatusMessages          []StatusMessage `json:"statusMessages"`
	ErrorMessage            string          `json:"errorMessage"`
	DownloadClient          string          `json:"downloadClient"`
	Indexer                 string          `json:"indexer"`
	Protocol                string          `json:"protocol"`
	OutputPath              string          `json:"outputPath"`
	Added                   string          `json:"added"`
	EstimatedCompletionTime string          `json:"estimatedCompletionTime"`
}

// QueueSeries is the part of a queue record's series we read.
type QueueSeries struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
}

// QueuePage is GET /queue's paged answer.
type QueuePage struct {
	Page         int         `json:"page"`
	PageSize     int         `json:"pageSize"`
	TotalRecords int         `json:"totalRecords"`
	Records      []QueueItem `json:"records"`
}

// Rejection is why Sonarr will not import a file.
type Rejection struct {
	Reason string `json:"reason"`
	Type   string `json:"type"` // permanent or temporary
}

// ImportCandidate is a ManualImportResource (GET /manualimport, and the
// reprocess answer of POST /manualimport).
type ImportCandidate struct {
	ID                int            `json:"id"`
	Path              string         `json:"path"`
	RelativePath      string         `json:"relativePath"`
	FolderName        string         `json:"folderName"`
	Name              string         `json:"name"`
	Size              int64          `json:"size"`
	Series            *Series        `json:"series"`
	SeriesID          int            `json:"seriesId"` // the reprocess reply names the series by id only (research §7.3)
	SeasonNumber      *int           `json:"seasonNumber"`
	Episodes          []Episode      `json:"episodes"`
	ReleaseGroup      string         `json:"releaseGroup"`
	Quality           *QualityModel  `json:"quality"`
	Languages         []Language     `json:"languages"`
	CustomFormats     []CustomFormat `json:"customFormats"`
	CustomFormatScore int            `json:"customFormatScore"`
	IndexerFlags      int            `json:"indexerFlags"`
	ReleaseType       string         `json:"releaseType"`
	DownloadID        string         `json:"downloadId"`
	Rejections        []Rejection    `json:"rejections"`
}

// Command is a CommandResource.
type Command struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	CommandName string `json:"commandName"`
	Status      string `json:"status"`
	Result      string `json:"result"`
	Message     string `json:"message"`
	Queued      string `json:"queued"`
	Started     string `json:"started"`
	Ended       string `json:"ended"`
	Duration    string `json:"duration"`
	Trigger     string `json:"trigger"`
}

// MediaManagement is the part of GET /config/mediamanagement we read.
type MediaManagement struct {
	RecycleBin string `json:"recycleBin"`
	// AutoUnmonitor is "Unmonitor Deleted Episodes": an episode whose file
	// is deleted by hand stops being monitored.
	AutoUnmonitor bool `json:"autoUnmonitorPreviouslyDownloadedEpisodes"`
}
