package handlers

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/processing"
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
	// local 标记本机回环监听：跳过管理口令校验，但保留 Host/CORS/
	// 请求形态防护（#732）。安全锚点是「浏览器连到的是本机」这一
	// 物理事实，而非可伪造的请求头。
	local bool
}

var manualUSD = regexp.MustCompile(`^(0|[1-9][0-9]{0,7})(\.[0-9]{1,6})?$`)

func manualGrant(c *gin.Context, org string, now time.Time) (aibudget.Observation, error) {
	var in struct {
		ConfirmedCeiling int64  `json:"confirmedCeiling"`
		BudgetPercent    *int64 `json:"budgetPercent"`
		PreviousObserved int64  `json:"previousObserved"`
		Remaining        string `json:"remaining"`
		Expires          string `json:"expires"`
	}
	var o aibudget.Observation
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512))
	dec.DisallowUnknownFields()
	if c.ContentType() != "application/json" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !manualUSD.MatchString(in.Remaining) ||
		(in.BudgetPercent != nil && (*in.BudgetPercent < 0 || *in.BudgetPercent > 100)) {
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
	return aibudget.Observation{
		Manual: true, ConfirmedCeiling: in.ConfirmedCeiling, BudgetPercent: in.BudgetPercent, PreviousObserved: in.PreviousObserved,
		Org: org, Batch: "manual-" + strconv.FormatInt(expiry.Unix(), 10),
		Remaining: amount, Observed: now.UnixMilli(), Expires: expiry.UnixMilli(),
	}, nil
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

// LocalPortHandler 公示本机回环管理监听端口（0=未启用）。
// 仅是端口号，无敏感信息；页面据此直连归属实例的本地监听，
// 避免多实例场景下连到别的实例（#732 评审 P1）。
func LocalPortHandler(port int) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, gin.H{"port": port})
	}
}

// RegisterGrantAdminLocal 返回仅服务本机回环的管理入口：免管理口令，
// 但仅允许 127.0.0.1/localhost 的 Host，并拒绝跨站与不可预检的请求。
// 调用方必须把它绑定在 127.0.0.1 上（main 侧硬校验）；该入口不进入
// 任何隧道或反向代理配置，远程链路永远走带口令的注册路由。
func RegisterGrantAdminLocal(db *gorm.DB, live ...*airouting.Live) http.Handler {
	return localAdminRoutes(db, nil, live...)
}

func LocalAdminWithPlayback(db *gorm.DB, live *airouting.Live, service *processing.Service) http.Handler {
	return localAdminRoutes(db, service, live)
}

func localAdminRoutes(db *gorm.DB, service *processing.Service, live ...*airouting.Live) http.Handler {
	org := os.Getenv("MAGICPODCAST_GRANT_ORG")
	project := os.Getenv("MAGICPODCAST_GRANT_PROJECT")
	a := &grantAdmin{ledger: aibudget.Ledger{DB: db, Org: org, Project: project}, secret: os.Getenv("MAGICPODCAST_GRANT_ADMIN_TOKEN"), local: true}
	if len(live) > 0 && live[0] != nil {
		a.ledger = live[0].Ledger()
	}
	g := gin.New()
	g.Use(gin.Recovery())
	g.Use(a.localAccessGuard)
	a.register(g.Group("/api/v1"))
	RegisterPlaybackAdmin(g.Group("/api/v1"), service, true)
	return g
}

// localAccessGuard 为本机监听做三件事：Host 限定本机（防 DNS 重绑定）、
// 变更请求必须携带自定义头（强制浏览器预检，挡住本地恶意网页的
// no-cors 简单请求）、CORS 仅对回环来源放行（阻断跨源读取）。
func (a *grantAdmin) localAccessGuard(c *gin.Context) {
	host := strings.ToLower(c.Request.Host)
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	if host != "127.0.0.1" && host != "localhost" {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	origin := c.GetHeader("Origin")
	originOK := false
	if origin != "" {
		rest, ok := strings.CutPrefix(origin, "http://")
		if !ok {
			rest, ok = strings.CutPrefix(origin, "https://")
		}
		if ok {
			originHost := rest
			if i := strings.LastIndex(originHost, ":"); i >= 0 {
				originHost = originHost[:i]
			}
			originHost = strings.Trim(originHost, "[]")
			originOK = originHost == "127.0.0.1" || originHost == "localhost"
		}
	}
	if origin != "" {
		if originOK {
			c.Header("Vary", "Origin")
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "X-MagicPodcast-Local, Content-Type")
			c.Header("Access-Control-Max-Age", "600")
		}
		if c.Request.Method == http.MethodOptions {
			if originOK {
				c.AbortWithStatus(http.StatusNoContent)
			} else {
				c.AbortWithStatus(http.StatusForbidden)
			}
			return
		}
	}
	if c.Request.Method != http.MethodGet && c.GetHeader("X-MagicPodcast-Local") == "" {
		// 变更请求缺少自定义头：要么不是本页面发起（预检已挡），
		// 要么是绕过预检的简单请求——一律拒绝。
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	c.Next()
}

func (a *grantAdmin) register(g *gin.RouterGroup) {
	g.GET("/admin/grant", a.handle)
	g.POST("/admin/grant/calibrate", a.handle)
	g.POST("/admin/grant/approve", a.handle)
	g.POST("/admin/grant/stop", a.handle)
	g.POST("/admin/grant/subscription/:entry", a.handle)
}

func adminSecretConfigured(secret string) bool {
	return len(secret) >= 24 && !strings.HasPrefix(secret, "sk-")
}

func adminTokenMatches(c *gin.Context, secret string) bool {
	token := sha256.Sum256([]byte(c.GetHeader("X-MagicPodcast-Admin")))
	expected := sha256.Sum256([]byte(secret))
	return subtle.ConstantTimeCompare(token[:], expected[:]) == 1
}

func (a *grantAdmin) handle(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	fail := func(status int, code string) { c.JSON(status, gin.H{"error": code}) }
	entry := c.Param("entry")
	stop := strings.HasSuffix(c.FullPath(), "/grant/stop") || entry != ""
	unconfigured := a.ledger.DB == nil || !strings.HasPrefix(a.ledger.Org, "org-") || !strings.HasPrefix(a.ledger.Project, "proj_")
	if !a.local && !adminSecretConfigured(a.secret) {
		unconfigured = true
	}
	if unconfigured {
		fail(503, "unconfigured")
		return
	}
	if !a.local && !adminTokenMatches(c, a.secret) {
		fail(403, "forbidden")
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == "POST" {
		// 本机监听允许跨端口（127.0.0.1:页面端口 → 127.0.0.1:监听端口）
		// 的请求：来源防护由 localAccessGuard 的预检与自定义头承担。
		crossSite := c.GetHeader("Sec-Fetch-Site") == "cross-site" && !a.local
		if stop && c.Request.ContentLength != 0 || c.Request.URL.RawQuery != "" || crossSite {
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
				Observed, ConfirmedCeiling                      int64
				Exclusive, NoPaid, Limits, PlanOnly, AcceptRisk bool
			}
			dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512))
			dec.DisallowUnknownFields()
			if c.ContentType() != "application/json" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !in.Exclusive || !in.NoPaid || !in.Limits || !in.PlanOnly || !in.AcceptRisk {
				fail(400, "confirmation")
				return
			}
			if a.ledger.Approve(ctx, in.Observed, in.ConfirmedCeiling, in.Profiles...) != nil {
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
				if errors.Is(err, aibudget.ErrBudgetChanged) {
					fail(409, "budget_changed")
				} else if errors.Is(err, aibudget.ErrDenied) || errors.Is(err, aibudget.ErrConflict) {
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
