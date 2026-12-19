package handlers

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"magicpodcast/internal/airouting"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"magicpodcast/internal/aibudget"
)

type grantAdmin struct {
	ledger aibudget.Ledger
	secret string
	lock   sync.Mutex
}

var manualUSD = regexp.MustCompile(`^(0|[1-9][0-9]{0,7})(\.[0-9]{1,6})?$`)

func manualGrant(c *gin.Context, org string, now time.Time) (aibudget.Observation, error) {
	var in struct {
		Remaining string `json:"remaining"`
		Expires   string `json:"expires"`
	}
	var o aibudget.Observation
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512))
	dec.DisallowUnknownFields()
	if c.ContentType() != "application/json" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !manualUSD.MatchString(in.Remaining) {
		return o, aibudget.ErrDenied
	}
	expiry, err := time.Parse(time.RFC3339, in.Expires)
	if err != nil || expiry.Unix() <= now.Unix() || expiry.Nanosecond() != 0 {
		return o, aibudget.ErrDenied
	}
	whole, part, _ := strings.Cut(in.Remaining, ".")
	amount, err := strconv.ParseInt(whole+(part + "000000")[:6], 10, 64)
	if err != nil {
		return o, aibudget.ErrDenied
	}
	return aibudget.Observation{Manual: true, Org: org, Batch: "manual-" + strconv.FormatInt(expiry.Unix(), 10), Remaining: amount, Observed: now.UnixMilli(), Expires: expiry.UnixMilli()}, nil
}

func RegisterGrantAdmin(group *gin.RouterGroup, db *gorm.DB, live ...*airouting.Live) {
	org := os.Getenv("MAGICPODCAST_GRANT_ORG")
	project := os.Getenv("MAGICPODCAST_GRANT_PROJECT")
	a := &grantAdmin{ledger: aibudget.Ledger{DB: db, Org: org, Project: project}, secret: os.Getenv("MAGICPODCAST_GRANT_ADMIN_TOKEN")}
	if len(live) > 0 && live[0] != nil {
		a.ledger = live[0].Ledger()
	}
	a.register(group)
}
func (a *grantAdmin) register(g *gin.RouterGroup) {
	g.GET("/admin/grant", a.handle)
	g.POST("/admin/grant/calibrate", a.handle)
	g.POST("/admin/grant/approve", a.handle)
	g.POST("/admin/grant/stop", a.handle)
	g.POST("/admin/grant/subscription/:entry", a.handle)
}
func (a *grantAdmin) handle(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	fail := func(status int, code string) { c.JSON(status, gin.H{"error": code}) }
	entry := c.Param("entry")
	stop := strings.HasSuffix(c.FullPath(), "/grant/stop") || entry != ""
	if len(a.secret) < 24 || strings.HasPrefix(a.secret, "sk-") || a.ledger.DB == nil || !strings.HasPrefix(a.ledger.Org, "org-") || !strings.HasPrefix(a.ledger.Project, "proj_") {
		fail(503, "unconfigured")
		return
	}
	token := sha256.Sum256([]byte(c.GetHeader("X-MagicPodcast-Admin")))
	expected := sha256.Sum256([]byte(a.secret))
	if subtle.ConstantTimeCompare(token[:], expected[:]) != 1 {
		fail(403, "forbidden")
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == "POST" {
		if stop && c.Request.ContentLength != 0 || c.Request.URL.RawQuery != "" || c.GetHeader("Sec-Fetch-Site") == "cross-site" {
			fail(400, "invalid")
			return
		}
		if stop {
			var stopErr error
			if entry == "" {
				stopErr = a.ledger.PauseAPI(ctx, true)
			} else {
				stopErr = a.ledger.OnlySubscription(ctx, entry)
				if errors.Is(stopErr, aibudget.ErrDenied) {
					fail(400, "invalid")
					return
				}
			}
			if stopErr != nil {
				fail(503, "ledger")
				return
			}
			c.JSON(200, gin.H{"stopped": true})
			return
		}
		if !a.lock.TryLock() {
			fail(409, "busy")
			return
		}
		defer a.lock.Unlock()
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		if strings.HasSuffix(c.FullPath(), "/grant/approve") {
			var in struct {
				Profiles                                        []string
				Observed                                        int64
				Exclusive, NoPaid, Limits, PlanOnly, AcceptRisk bool
			}
			dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512))
			dec.DisallowUnknownFields()
			if c.ContentType() != "application/json" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !in.Exclusive || !in.NoPaid || !in.Limits || !in.PlanOnly || !in.AcceptRisk {
				fail(400, "confirmation")
				return
			}
			if a.ledger.Approve(ctx, in.Observed, in.Profiles...) != nil {
				fail(409, "not_ready")
				return
			}
		} else {
			started := time.Now()
			observation, err := manualGrant(c, a.ledger.Org, started)
			if err != nil {
				fail(400, "invalid")
				return
			}
			// A manual balance cannot prove which local receipts the provider included.
			if err = a.ledger.Calibrate(ctx, observation, started, 0); err != nil {
				if errors.Is(err, aibudget.ErrDenied) || errors.Is(err, aibudget.ErrConflict) {
					fail(409, "unverified")
				} else {
					fail(503, "ledger")
				}
				return
			}
		}
	}
	snapshot, err := a.ledger.Latest(ctx)
	if err != nil {
		fail(503, "ledger")
		return
	}
	stops, err := a.ledger.Stops(ctx)
	if err != nil {
		fail(503, "ledger")
		return
	}
	entries, err := a.ledger.Entries(ctx)
	if err != nil {
		fail(503, "ledger")
		return
	}
	g, err := a.ledger.Trial(ctx)
	if err != nil {
		fail(503, "ledger")
		return
	}
	speeds, err := a.ledger.Speeds(ctx)
	if err != nil {
		fail(503, "ledger")
		return
	}
	profiles, err := a.ledger.ApprovedProfiles(ctx, g)
	if err != nil {
		fail(503, "ledger")
		return
	}
	usage, err := a.ledger.Usage(ctx)
	if err != nil {
		fail(503, "ledger")
		return
	}
	ready := a.ledger.TrialKey != ""
	c.JSON(200, gin.H{"snapshot": snapshot, "configured": ready, "speeds": speeds, "profiles": profiles, "pilot": ready && len(profiles) > 0, "stops": stops, "entries": entries, "usage": usage})
}
