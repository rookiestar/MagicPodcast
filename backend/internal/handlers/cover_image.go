package handlers

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/publicsuffix"
	"gorm.io/gorm"

	"magicpodcast/internal/models"
)

// StoredCover resolves the image from a local record. Outside URLs are never
// taken from the request. The version in the path is for the browser and image
// optimizer caches; the backend shares downloaded bytes by source URL.
func (h *ImageHandler) StoredCover(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		version, size := c.Param("version"), c.Param("size")
		if _, err := strconv.ParseUint(version, 16, 32); len(version) != 8 || err != nil ||
			c.Request.URL.RawQuery != "" || (size != "" && size != "small") {
			c.Status(http.StatusBadRequest)
			return
		}

		query := db.WithContext(c.Request.Context())
		var sources struct {
			CoverURL    string
			FallbackURL string
		}
		switch c.Param("kind") {
		case "podcasts":
			query = query.Model(&models.Podcast{}).Select("custom_cover_url AS cover_url, cover_url AS fallback_url")
		case "episodes":
			query = query.Model(&models.Episode{}).Select("image_url AS cover_url")
		case "collection-items":
			query = query.Model(&models.EpisodeCollectionItem{}).Select("image_url AS cover_url, podcast_cover_url AS fallback_url")
		default:
			c.Status(http.StatusNotFound)
			return
		}
		err = query.Where("id = ?", id).Take(&sources).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.Status(http.StatusNotFound)
			return
		}
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}

		source := strings.TrimSpace(sources.CoverURL)
		if source == "" {
			source = strings.TrimSpace(sources.FallbackURL)
		}
		if source == "" {
			c.Status(http.StatusNotFound)
			return
		}
		target, err := validatePublicCoverURL(source)
		if err != nil {
			c.Status(http.StatusForbidden)
			return
		}
		// The legacy proxy must never reuse a cached response
		// fetched under this route's broader policy.
		if size == "small" {
			if thumbnail := xiaoyuzhouCoverThumbnail(target); thumbnail != nil {
				h.serveRemoteImage(c, thumbnail, h.coverClient, "cover:small:"+target.String(), target)
				return
			}
		}
		h.serveRemoteImage(c, target, h.coverClient, "cover:"+target.String(), nil)
	}
}

func validatePublicCoverURL(rawURL string) (*url.URL, error) {
	target, err := parseRemoteImageURL(rawURL)
	if err != nil {
		return nil, err
	}
	host := normalizeImageHostname(target.Hostname())
	tld := strings.LastIndexByte(host, '.')
	if tld <= 0 {
		return nil, errImageHostNotAllow
	}
	if _, icann := publicsuffix.PublicSuffix(host[tld+1:]); !icann {
		return nil, errImageHostNotAllow
	}
	return target, nil
}

// Only unsigned image.xyzcdn.net originals have the verified @small variant.
func xiaoyuzhouCoverThumbnail(original *url.URL) *url.URL {
	if normalizeImageHostname(original.Hostname()) != "image.xyzcdn.net" ||
		original.RawQuery != "" || original.ForceQuery || original.Fragment != "" ||
		original.Path == "" || strings.HasSuffix(original.Path, "/") ||
		strings.Contains(original.Path, "@") {
		return nil
	}
	thumbnail := *original
	thumbnail.Path += "@small"
	if thumbnail.RawPath != "" {
		thumbnail.RawPath += "@small"
	}
	return &thumbnail
}
