package config

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDistConfigParsesWithNewFields(t *testing.T) {
	// Locate the dist template relative to the module root.
	candidates := []string{
		"../../configs/config.dist.yaml",
		"../../../configs/config.dist.yaml",
	}
	var path string
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			path = filepath.Clean(c)
			break
		}
	}
	if path == "" {
		t.Skip("config.dist.yaml not found from test working dir")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read dist config: %v", err)
	}
	cfg := DefaultConfig()
	if err := yaml.Unmarshal(data, cfg); err != nil {
		t.Fatalf("dist config does not parse: %v", err)
	}
	if cfg.SplitMode != SplitModeDomesticDirect {
		t.Fatalf("dist SplitMode = %q, want domestic_direct", cfg.SplitMode)
	}
	if len(cfg.ForeignDomains) == 0 {
		t.Fatal("dist ForeignDomains is empty")
	}
	if len(cfg.DomesticDomains) == 0 {
		t.Fatal("dist DomesticDomains is empty")
	}
	if cfg.RouteEntryLimit != DefaultRouteEntryLimit {
		t.Fatalf("dist RouteEntryLimit = %d, want %d", cfg.RouteEntryLimit, DefaultRouteEntryLimit)
	}
	// 2026-11-29 重建后的每一类都要在发布模板里。
	want := []string{"gemini.google.com", "openai.com", "chatgpt.com", "canva.ai", "cdn.midjourney.com", "app.tapnow.ai", "i.pinimg.com", "api.hyper3d.com", "gmail.com", "google.com", "youtube.com", "pornhub.com", "x.com", "twitter.com", "github.com", "gitlab.com", "z-lib.id", "tripo3d.ai", "data.tripo3d.com", "colab.google", "colab.research.google.com", "minimax.io", "hailuoai.video", "notebook.google", "notebook.google.com", "notebooklm-pa.googleapis.com", "jules.google", "jules.googleapis.com", "photos.google.com", "photoslibrary.googleapis.com", "one.google.com", "play.google.com"}
	set := map[string]struct{}{}
	for _, d := range cfg.ForeignDomains {
		set[d] = struct{}{}
	}
	for _, w := range want {
		if _, ok := set[w]; !ok {
			t.Fatalf("dist ForeignDomains missing %q", w)
		}
	}
	domesticWant := []string{"weixin.qq.com", "tim.qq.com", "bilibili.com", "taobao.com", "tmall.com", "aliyun.com", "jd.com", "goofish.com", "xiaohongshu.com", "douyin.com", "pinduoduo.com", "icbc.com.cn", "5211game.com"}
	domesticSet := map[string]struct{}{}
	for _, d := range cfg.DomesticDomains {
		domesticSet[d] = struct{}{}
	}
	for _, w := range domesticWant {
		if _, ok := domesticSet[w]; !ok {
			t.Fatalf("dist DomesticDomains missing %q", w)
		}
	}
}
