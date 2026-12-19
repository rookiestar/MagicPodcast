package airouting

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gorm.io/gorm"
	"magicpodcast/internal/aibudget"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/openairesponses"
)

// Only the backend reads the project credential. The ledger stores a
// scope-bound fingerprint so rotating it requires a fresh approval.
type Live struct {
	router   *Router
	WorkRoot string
}

// validGrantKeyShape 报告赠额密钥的形态是否可接受：项目密钥（sk-proj-）与
// 服务账号密钥（sk-svcacct-）均为项目作用域，花费限额跟随 GRANT_* 指向的
// 项目；其余 sk- 形态（含遗留 org key）、过短或含空白的值一律拒绝。
func validGrantKeyShape(key string) bool {
	if !strings.HasPrefix(key, "sk-proj-") && !strings.HasPrefix(key, "sk-svcacct-") {
		return false
	}
	return len(key) >= 30 && !strings.ContainsAny(key, " \r\n\t")
}

func projectKey() string {
	if key, ok := os.LookupEnv("MAGICPODCAST_GRANT_API_KEY"); ok {
		return strings.TrimSpace(key)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(home, ".config", "magicpodcast", "grant-api-key")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func NewLive(db *gorm.DB, runtime codexruntime.Runtime, root, proxy string) *Live {
	l := aibudget.Ledger{DB: db, Org: os.Getenv("MAGICPODCAST_GRANT_ORG"), Project: os.Getenv("MAGICPODCAST_GRANT_PROJECT")}
	if runtime == nil || !strings.HasPrefix(l.Org, "org-") || !strings.HasPrefix(l.Project, "proj_") || len(os.Getenv("MAGICPODCAST_GRANT_ADMIN_TOKEN")) < 24 {
		return nil
	}
	key := projectKey()
	if !validGrantKeyShape(key) {
		return nil
	}
	l.TrialKey = fmt.Sprintf("%x", sha256.Sum256([]byte("trial-v2\x00"+l.Org+"\x00"+l.Project+"\x00"+key)))
	client, err := openairesponses.NewScoped(key, l.Org, l.Project, proxy)
	if err != nil || l.Recover(context.Background()) != nil {
		return nil
	}
	r := &Router{Ledger: l, API: client.Run, Subscription: Subscription{Runtime: runtime}.Run}
	return newLive(r, root)
}
func newLive(r *Router, root string) *Live {
	l := r.Ledger
	r.Policy = func(s Step) Policy {
		g, err := l.Trial(context.Background())
		if err != nil || g.TrialKey == "" || g.TrialKey != l.TrialKey || g.ID != s.Grant || s.Input.Selection == nil {
			return Policy{}
		}
		sel := *s.Input.Selection
		allowed, e := l.ApprovedProfiles(context.Background(), g)
		key := string(sel.ID)
		if sel.Fast {
			key += "-fast"
		}
		if e != nil || !slices.Contains(allowed, key) {
			return Policy{}
		}
		return Policy{Mode: "enabled", Grant: g, ProjectLimit: aibudget.TrialLimit, KeyLimit: aibudget.TrialLimit, Dedicated: true, HardLimitsEnforced: true, RechargeOff: true, NoPurchasedBalance: true, SharedSpendBounded: true, PlanOnly: true, Verified: map[Capability]bool{{"api", sel}: true, {"subscription", sel}: true}}
	}
	return &Live{router: r, WorkRoot: root}
}
func (v *Live) Ledger() aibudget.Ledger { return v.router.Ledger }
func (v *Live) Bind(ctx context.Context, id string) context.Context {
	if _, ok := FromContext(ctx); ok || v == nil {
		return ctx
	}
	g, err := v.router.Ledger.Trial(ctx)
	if err != nil || g.TrialKey == "" || g.TrialKey != v.router.Ledger.TrialKey {
		return ctx
	}
	allowed, e := v.router.Ledger.ApprovedProfiles(ctx, g)
	if e != nil || len(allowed) == 0 {
		return ctx
	}
	for _, background := range []string{"identity", "synthesis"} {
		if strings.HasPrefix(id, background+"/") && !slices.Contains(allowed, background) {
			return ctx
		}
	}
	return v.router.Bind(ctx, id, g.ID, func() bool { return ctx.Err() == nil }, func(req codexruntime.ExecutionRequest) int64 {
		// Byte fallback bounds text tokens. Include escaped schema and framing.
		return int64(len(req.Prompt) + 6*len(req.OutputSchema) + 4096)
	})
}
