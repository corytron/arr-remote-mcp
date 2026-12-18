package radarr

import (
	"encoding/json"
	"strconv"
)

// Resource shapes of Radarr's /api/v3 (research note §1, §6, §8). Only the
// fields the tools use are declared, so only they are decoded. Never declared,
// on purpose: images and remote posters, trailer ids, websites, ratings,
// keywords, media info of a list row, download and info URLs, magnets and
// guids, and the provider settings (`fields`). No type has a map: claude.ai
// drops a tool whose schema has one.

// Quality is a quality's identity.
type Quality struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source,omitempty"`
	Resolution int    `json:"resolution,omitempty"`
	Modifier   string `json:"modifier,omitempty"`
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

// Language is a language as Radarr names it.
type Language struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// CustomFormat names a matched custom format.
type CustomFormat struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// MovieRef is the part of an embedded movie record (queue, history,
// blocklist, import candidate, parse) we read.
type MovieRef struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	Year   int    `json:"year"`
	TmdbID int    `json:"tmdbId"`
}

// CollectionRef is the collection a movie belongs to.
type CollectionRef struct {
	Title  string `json:"title"`
	TmdbID int    `json:"tmdbId"`
}

// AlternateTitle is one of a movie's alternate titles.
type AlternateTitle struct {
	Title      string `json:"title"`
	SourceType string `json:"sourceType,omitempty"`
}

// FileBrief is a movie file as a list, calendar or wanted row carries it:
// no media info, no path.
type FileBrief struct {
	ID                  int            `json:"id"`
	MovieID             int            `json:"movieId"`
	RelativePath        string         `json:"relativePath"`
	Size                int64          `json:"size"`
	DateAdded           string         `json:"dateAdded"`
	SceneName           string         `json:"sceneName"`
	ReleaseGroup        string         `json:"releaseGroup"`
	Edition             string         `json:"edition"`
	Languages           []Language     `json:"languages"`
	Quality             *QualityModel  `json:"quality"`
	CustomFormats       []CustomFormat `json:"customFormats"`
	CustomFormatScore   int            `json:"customFormatScore"`
	IndexerFlags        int            `json:"indexerFlags"`
	QualityCutoffNotMet bool           `json:"qualityCutoffNotMet"`
}

// MediaInfo is the short form of a file's media info: codecs and the counts
// of streams, not the streams.
type MediaInfo struct {
	VideoCodec            string  `json:"videoCodec"`
	VideoBitDepth         int     `json:"videoBitDepth"`
	VideoDynamicRange     string  `json:"videoDynamicRange"`
	VideoDynamicRangeType string  `json:"videoDynamicRangeType"`
	Resolution            string  `json:"resolution"`
	AudioCodec            string  `json:"audioCodec"`
	AudioChannels         float64 `json:"audioChannels"`
	AudioStreamCount      int     `json:"audioStreamCount"`
	AudioLanguages        string  `json:"audioLanguages"`
	Subtitles             string  `json:"subtitles"`
	RunTime               string  `json:"runTime"`
}

// MovieFile is a movie file with its media info (GET /movie/{id}).
type MovieFile struct {
	FileBrief
	MediaInfo *MediaInfo `json:"mediaInfo"`
}

// MovieSummary is a movie as a list, calendar, wanted or lookup row: the
// small struct the cached `GET /movie` answer is read into. The rows hold
// dates that can be null ("" here), `hasFile` can be null (false).
type MovieSummary struct {
	ID                  int            `json:"id"` // 0 for a lookup result not in the library
	Title               string         `json:"title"`
	OriginalTitle       string         `json:"originalTitle,omitempty"`
	SortTitle           string         `json:"sortTitle,omitempty"`
	Year                int            `json:"year"`
	TmdbID              int            `json:"tmdbId"`
	ImdbID              string         `json:"imdbId,omitempty"`
	TitleSlug           string         `json:"titleSlug,omitempty"`
	Status              string         `json:"status"` // tba, announced, inCinemas, released, deleted
	Monitored           bool           `json:"monitored"`
	MinimumAvailability string         `json:"minimumAvailability"` // tba, announced, inCinemas, released
	IsAvailable         bool           `json:"isAvailable"`
	HasFile             bool           `json:"hasFile"`
	SizeOnDisk          int64          `json:"sizeOnDisk"`
	QualityProfileID    int            `json:"qualityProfileId"`
	Tags                []int          `json:"tags"`
	Path                string         `json:"path,omitempty"`
	RootFolderPath      string         `json:"rootFolderPath,omitempty"`
	Folder              string         `json:"folder,omitempty"` // lookup results: the folder name Radarr would use
	Added               string         `json:"added,omitempty"`
	Runtime             int            `json:"runtime,omitempty"`
	InCinemas           string         `json:"inCinemas,omitempty"`
	DigitalRelease      string         `json:"digitalRelease,omitempty"`
	PhysicalRelease     string         `json:"physicalRelease,omitempty"`
	ReleaseDate         string         `json:"releaseDate,omitempty"`
	LastSearchTime      string         `json:"lastSearchTime,omitempty"`
	Collection          *CollectionRef `json:"collection,omitempty"`
	File                *FileBrief     `json:"movieFile,omitempty"`
}

// Movie is one movie as GET /movie/{id} and a lookup answer it: the summary
// plus overview, genres, alternate titles and the file with its media info.
// File (depth 0) shadows MovieSummary.File for both Go and JSON.
type Movie struct {
	MovieSummary
	Overview         string           `json:"overview,omitempty"`
	Studio           string           `json:"studio,omitempty"`
	Certification    string           `json:"certification,omitempty"`
	Genres           []string         `json:"genres,omitempty"`
	OriginalLanguage *Language        `json:"originalLanguage,omitempty"`
	AlternateTitles  []AlternateTitle `json:"alternateTitles,omitempty"`
	File             *MovieFile       `json:"movieFile,omitempty"`
}

// CollectionMovie is one movie of a collection, in the library or not.
type CollectionMovie struct {
	TmdbID     int    `json:"tmdbId"`
	Title      string `json:"title"`
	Year       int    `json:"year"`
	Status     string `json:"status"`
	IsExisting bool   `json:"isExisting"`
	IsExcluded bool   `json:"isExcluded"`
}

// Collection is a collection with counts of how many of its movies are in
// the library. InLibrary and MovieCount are worked out by the client.
type Collection struct {
	ID                  int               `json:"id"`
	Title               string            `json:"title"`
	TmdbID              int               `json:"tmdbId"`
	Monitored           bool              `json:"monitored"`
	SearchOnAdd         bool              `json:"searchOnAdd"`
	QualityProfileID    int               `json:"qualityProfileId"`
	RootFolderPath      string            `json:"rootFolderPath,omitempty"`
	MinimumAvailability string            `json:"minimumAvailability"`
	MissingMovies       int               `json:"missingMovies"`
	Tags                []int             `json:"tags"`
	Movies              []CollectionMovie `json:"movies"`
	MovieCount          int               `json:"movieCount"`
	InLibrary           int               `json:"inLibrary"`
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

// FormatItem is a custom format's score in one profile. It is the only
// source of custom-format names and scores: GET /customformat is never read.
type FormatItem struct {
	Format int    `json:"format"`
	Name   string `json:"name"`
	Score  int    `json:"score"`
}

// QualityProfile is a QualityProfileResource. Language is the wanted
// language (id -1, "Any", or Original, ...).
type QualityProfile struct {
	ID                    int           `json:"id"`
	Name                  string        `json:"name"`
	UpgradeAllowed        bool          `json:"upgradeAllowed"`
	Cutoff                int           `json:"cutoff"`
	Items                 []ProfileItem `json:"items"`
	MinFormatScore        int           `json:"minFormatScore"`
	CutoffFormatScore     int           `json:"cutoffFormatScore"`
	MinUpgradeFormatScore int           `json:"minUpgradeFormatScore"`
	FormatItems           []FormatItem  `json:"formatItems"`
	Language              *Language     `json:"language"`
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
// without its settings: name, implementation, protocol, enable flags,
// priority and tags only (multi-app.md §6, D13).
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
	Enabled                 *bool  `json:"enabled,omitempty"`                 // import lists
	EnableAuto              *bool  `json:"enableAuto,omitempty"`              // import lists
	Priority                int    `json:"priority,omitempty"`
	Tags                    []int  `json:"tags"`
}

// StatusMessage is one of a queue item's status messages.
type StatusMessage struct {
	Title    string   `json:"title"`
	Messages []string `json:"messages"`
}

// QueueItem is a QueueResource. The Radarr queue has one record per movie.
// MovieID is nil for a download of an unknown movie. Indexer and
// DownloadClient are names.
type QueueItem struct {
	ID                      int             `json:"id"`
	DownloadID              string          `json:"downloadId"`
	Title                   string          `json:"title"`
	MovieID                 *int            `json:"movieId"`
	Movie                   *MovieRef       `json:"movie"`
	Quality                 *QualityModel   `json:"quality"`
	Languages               []Language      `json:"languages"`
	CustomFormats           []CustomFormat  `json:"customFormats"`
	CustomFormatScore       int             `json:"customFormatScore"`
	Size                    float64         `json:"size"`
	Sizeleft                float64         `json:"sizeleft"`
	TimeLeft                string          `json:"timeleft"`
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

// QueuePage is GET /queue's paged answer.
type QueuePage struct {
	Page         int         `json:"page"`
	PageSize     int         `json:"pageSize"`
	TotalRecords int         `json:"totalRecords"`
	Records      []QueueItem `json:"records"`
}

// QueueStatus is GET /queue/status: cheap counts for an overview.
type QueueStatus struct {
	TotalCount      int  `json:"totalCount"`
	Count           int  `json:"count"`
	UnknownCount    int  `json:"unknownCount"`
	Errors          bool `json:"errors"`
	Warnings        bool `json:"warnings"`
	UnknownErrors   bool `json:"unknownErrors"`
	UnknownWarnings bool `json:"unknownWarnings"`
}

// Rejection is why Radarr will not import a file.
type Rejection struct {
	Reason string `json:"reason"`
	Type   string `json:"type"` // permanent or temporary
}

// ImportCandidate is a ManualImportResource (GET /manualimport). Movie is nil
// when the file is not matched to a movie.
type ImportCandidate struct {
	ID                int            `json:"id"`
	Path              string         `json:"path"`
	RelativePath      string         `json:"relativePath"`
	FolderName        string         `json:"folderName"`
	Name              string         `json:"name"`
	Size              int64          `json:"size"`
	Movie             *MovieRef      `json:"movie"`
	ReleaseGroup      string         `json:"releaseGroup"`
	Quality           *QualityModel  `json:"quality"`
	Languages         []Language     `json:"languages"`
	CustomFormats     []CustomFormat `json:"customFormats"`
	CustomFormatScore int            `json:"customFormatScore"`
	IndexerFlags      int            `json:"indexerFlags"`
	DownloadID        string         `json:"downloadId"`
	Rejections        []Rejection    `json:"rejections"`
}

// Command is a CommandResource (the body is not decoded).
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

// WantedPage is GET /wanted/missing or /wanted/cutoff: rows are movies.
type WantedPage struct {
	Page         int            `json:"page"`
	PageSize     int            `json:"pageSize"`
	TotalRecords int            `json:"totalRecords"`
	Records      []MovieSummary `json:"records"`
}

// HistoryData is the allowlisted part of a history record's free-form
// `data` object. Radarr sends every value as a string. Not here, on purpose:
// downloadUrl, nzbInfoUrl, guid and the other keys (they can hold an
// indexer's key). Values of other JSON types are turned into text.
type HistoryData struct {
	Indexer            string `json:"indexer,omitempty"`
	DownloadClient     string `json:"downloadClient,omitempty"`
	DownloadClientName string `json:"downloadClientName,omitempty"`
	Protocol           string `json:"protocol,omitempty"`
	ReleaseGroup       string `json:"releaseGroup,omitempty"`
	Size               string `json:"size,omitempty"`
	CustomFormatScore  string `json:"customFormatScore,omitempty"`
	IndexerFlags       string `json:"indexerFlags,omitempty"`
	MovieMatchType     string `json:"movieMatchType,omitempty"`
	Message            string `json:"message,omitempty"`      // downloadFailed
	Reason             string `json:"reason,omitempty"`       // movieFileDeleted
	DroppedPath        string `json:"droppedPath,omitempty"`  // imports
	ImportedPath       string `json:"importedPath,omitempty"` // imports
}

// UnmarshalJSON reads the allowlisted keys and drops the rest.
func (d *HistoryData) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		*d = HistoryData{} // null or not an object: no data
		return nil
	}
	text := func(k string) string {
		v, ok := raw[k]
		if !ok {
			return ""
		}
		var s string
		if json.Unmarshal(v, &s) == nil {
			return s
		}
		if string(v) == "null" {
			return ""
		}
		var n json.Number
		if json.Unmarshal(v, &n) == nil {
			return n.String()
		}
		if bv, err := strconv.ParseBool(string(v)); err == nil {
			return strconv.FormatBool(bv)
		}
		return ""
	}
	*d = HistoryData{
		Indexer: text("indexer"), DownloadClient: text("downloadClient"), DownloadClientName: text("downloadClientName"),
		Protocol: text("protocol"), ReleaseGroup: text("releaseGroup"), Size: text("size"), CustomFormatScore: text("customFormatScore"),
		IndexerFlags: text("indexerFlags"), MovieMatchType: text("movieMatchType"), Message: text("message"), Reason: text("reason"),
		DroppedPath: text("droppedPath"), ImportedPath: text("importedPath"),
	}
	return nil
}

// HistoryRecord is a HistoryResource. EventType is Radarr's name.
type HistoryRecord struct {
	ID                  int            `json:"id"`
	MovieID             int            `json:"movieId"`
	SourceTitle         string         `json:"sourceTitle"`
	Languages           []Language     `json:"languages"`
	Quality             *QualityModel  `json:"quality"`
	CustomFormats       []CustomFormat `json:"customFormats"`
	CustomFormatScore   int            `json:"customFormatScore"`
	QualityCutoffNotMet bool           `json:"qualityCutoffNotMet"`
	Date                string         `json:"date"`
	DownloadID          string         `json:"downloadId"`
	EventType           string         `json:"eventType"`
	Data                HistoryData    `json:"data"`
	Movie               *MovieRef      `json:"movie"`
}

// HistoryPage is GET /history.
type HistoryPage struct {
	Page         int             `json:"page"`
	PageSize     int             `json:"pageSize"`
	TotalRecords int             `json:"totalRecords"`
	Records      []HistoryRecord `json:"records"`
}

// BlocklistRecord is a BlocklistResource (no release URLs are decoded).
type BlocklistRecord struct {
	ID            int            `json:"id"`
	MovieID       int            `json:"movieId"`
	SourceTitle   string         `json:"sourceTitle"`
	Languages     []Language     `json:"languages"`
	Quality       *QualityModel  `json:"quality"`
	CustomFormats []CustomFormat `json:"customFormats"`
	Date          string         `json:"date"`
	Protocol      string         `json:"protocol"`
	Indexer       string         `json:"indexer"`
	Message       string         `json:"message"`
	Movie         *MovieRef      `json:"movie"`
}

// BlocklistPage is GET /blocklist.
type BlocklistPage struct {
	Page         int               `json:"page"`
	PageSize     int               `json:"pageSize"`
	TotalRecords int               `json:"totalRecords"`
	Records      []BlocklistRecord `json:"records"`
}

// ParsedMovieInfo is the part of Radarr's parse of a release name we read.
type ParsedMovieInfo struct {
	MovieTitles  []string      `json:"movieTitles"`
	Year         int           `json:"year"`
	Edition      string        `json:"edition"`
	Quality      *QualityModel `json:"quality"`
	Languages    []Language    `json:"languages"`
	ReleaseGroup string        `json:"releaseGroup"`
	TmdbID       int           `json:"tmdbId"`
}

// ParseResult is GET /parse. Movie is nil when nothing in the library matches.
type ParseResult struct {
	Title             string           `json:"title"`
	ParsedMovieInfo   *ParsedMovieInfo `json:"parsedMovieInfo"`
	Movie             *MovieRef        `json:"movie"`
	Languages         []Language       `json:"languages"`
	CustomFormats     []CustomFormat   `json:"customFormats"`
	CustomFormatScore int              `json:"customFormatScore"`
}
