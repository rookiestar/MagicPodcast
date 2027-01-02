package models

import (
	"strings"
	"time"
)

const (
	VideoAvailabilityUnknown     = "unknown"
	VideoAvailabilityUnavailable = "unavailable"
	VideoAvailabilityAvailable   = "available"
	VideoAvailabilityConstraint  = "chk_episodes_video_availability"
)

// NormalizeVideoAvailability maps stored or inbound values onto the public
// tri-state. Empty and unrecognized values are unknown so a failed probe never
// pretends the episode has no video.
func NormalizeVideoAvailability(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case VideoAvailabilityAvailable:
		return VideoAvailabilityAvailable
	case VideoAvailabilityUnavailable:
		return VideoAvailabilityUnavailable
	default:
		return VideoAvailabilityUnknown
	}
}

const EpisodeDiscoveryRecentLegacyIndexName = "idx_episodes_discovery_recent"
const EpisodeActiveLinkIndexName = "idx_episodes_active_link"

const EpisodeDiscoveryRecentIndexName = "idx_episodes_discovery_recent_ms"
const EpisodePublishedOrderIndexName = "idx_episodes_deleted_published_id_desc"

const EpisodeDiscoveryRecentLegacyIndexSQL = `CREATE INDEX ` + EpisodeDiscoveryRecentLegacyIndexName + `
	ON episodes (julianday(COALESCE(fetched_at, created_at)) DESC, id DESC)
	WHERE deleted_at IS NULL AND collection_only = 0`

const EpisodeDiscoveryRecentIndexSQL = `CREATE INDEX ` + EpisodeDiscoveryRecentIndexName + `
	ON episodes (discovery_recent_ms DESC, id DESC)
	WHERE deleted_at IS NULL AND collection_only = 0`

const EpisodePublishedOrderIndexSQL = `CREATE INDEX IF NOT EXISTS ` + EpisodePublishedOrderIndexName + `
	ON episodes (deleted_at, published_date DESC, id DESC)`

// Episode 播客单集模型
type Episode struct {
	HistoryImport bool `json:"-"`
	BaseModel

	// 关联关系
	PodcastID uint    `gorm:"not null;index" json:"podcast_id"`              // 所属节目 ID
	Podcast   Podcast `gorm:"foreignKey:PodcastID" json:"podcast,omitempty"` // 所属节目

	// 单集信息
	EpisodeNo     string    `gorm:"size:64" json:"episode_no"`      // 期号（支持"番外1"等字符串）
	Title         string    `gorm:"size:512;not null" json:"title"` // 单集标题
	MediumURL     string    `gorm:"size:512" json:"medium_url"`     // 音频文件 URL
	ShowNotes     string    `gorm:"type:text" json:"show_notes"`    // 节目详情/show notes
	PublishedDate time.Time `json:"published_date"`                 // 发布日期

	// RSS 与播放元数据
	Duration        int        `gorm:"default:0" json:"duration"`                                                    // 音频时长（秒）
	Link            string     `gorm:"size:512;index:idx_episodes_active_link,where:deleted_at IS NULL" json:"link"` // 单集网页链接
	Content         string     `gorm:"type:text" json:"content"`                                                     // 完整内容（区别于description）
	ImageURL        string     `gorm:"size:512" json:"image_url"`                                                    // 单集封面图URL
	EnclosureType   string     `gorm:"size:100" json:"enclosure_type"`                                               // 音频MIME类型
	EnclosureLength int64      `gorm:"default:0" json:"enclosure_length"`                                            // 音频文件大小（字节）
	UpdatedDate     *time.Time `json:"updated_date"`                                                                 // 更新时间（区别于发布时间）

	// 同步相关
	GUID      string     `gorm:"size:255;uniqueIndex" json:"guid"` // RSS item GUID，用于去重（唯一索引）
	FetchedAt *time.Time `json:"fetched_at"`                       // 抓取时间

	// Read-only here. Managed migrations own the ordering index and the sync writer owns both clocks.
	DiscoveryRecentMS *int64 `gorm:"->;-:migration" json:"-"`
	DiscoveryBasis    string `gorm:"->;-:migration" json:"-"`
	SourceObservedNS  int64  `gorm:"->;-:migration" json:"-"`

	// CollectionOnly 标记仅由清单收录创建、尚未被普通同步实际识别的单集。
	// 这类单集不进入工作流最近更新和报告候选；普通同步真正匹配同一集后清除。
	CollectionOnly bool `gorm:"not null;default:false" json:"collection_only"`

	// 用户自定义
	MyRate int    `gorm:"default:0" json:"my_rate"` // 个人评分 (0-5)
	Notes  string `gorm:"type:text" json:"notes"`   // 个人备注

	// VideoAvailability is the persisted tri-state for Xiaoyuzhou video pages.
	// Empty and "unknown" both mean unknown; signed HLS is never stored here.
	VideoAvailability string `gorm:"size:16;not null;default:'';check:chk_episodes_video_availability,video_availability IN ('','unknown','unavailable','available')" json:"video_availability"`

	// 关联关系
	Tags []Tag `gorm:"many2many:episodes_tags;constraint:OnDelete:CASCADE" json:"tags,omitempty"`
}

// TableName 指定表名
func (Episode) TableName() string {
	return "episodes"
}
