package service

// Helm 仓库 index 解析缓存钉测（2026-12-20 第二轮）：
//   - 同一索引文件未变化时连续加载复用同一个已解析 *repo.IndexFile
//   - 文件被替换（refresh 改写）后自动重载新内容

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yi-nology/kubuddy-service/pkg/config"
)

func writeHelmMarketIndexFile(t *testing.T, path, version string) {
	t.Helper()
	body := "apiVersion: v1\nentries:\n  nginx:\n  - apiVersion: v2\n    name: nginx\n    version: " + version +
		"\n    urls:\n    - https://example.invalid/nginx-" + version + ".tgz\ngenerated: \"2026-01-01T00:00:00Z\"\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写索引文件失败: %v", err)
	}
}

func TestHelmMarketRepoIndexCacheReusesAndReloads(t *testing.T) {
	stateDir := t.TempDir()
	SetHelmStateDir(stateDir)
	t.Cleanup(func() { SetHelmStateDir("") })

	repos := "apiVersion: v1\nrepositories:\n  - name: r1\n    url: https://example.invalid/charts\n"
	if err := os.WriteFile(filepath.Join(stateDir, "kuboard-helm-repos.yaml"), []byte(repos), 0o644); err != nil {
		t.Fatalf("写仓库清单失败: %v", err)
	}
	idxDir := filepath.Join(stateDir, "kuboard-helm-cache", "repository")
	if err := os.MkdirAll(idxDir, 0o755); err != nil {
		t.Fatalf("建缓存目录失败: %v", err)
	}
	indexPath := filepath.Join(idxDir, "r1-index.yaml")
	defer helmRepoIndexCacheInvalidate(indexPath)
	writeHelmMarketIndexFile(t, indexPath, "1.0.0")

	s := &Services{Cfg: &config.Config{}}
	idx1, err := s.helmMarketLoadRepoIndex("r1")
	if err != nil {
		t.Fatalf("首次加载索引失败: %v", err)
	}
	idx2, err := s.helmMarketLoadRepoIndex("r1")
	if err != nil {
		t.Fatalf("二次加载索引失败: %v", err)
	}
	if idx1 != idx2 {
		t.Fatalf("索引文件未变化时应复用已解析缓存")
	}

	time.Sleep(20 * time.Millisecond)
	writeHelmMarketIndexFile(t, indexPath, "1.1.0")
	idx3, err := s.helmMarketLoadRepoIndex("r1")
	if err != nil {
		t.Fatalf("刷新后加载索引失败: %v", err)
	}
	if idx3 == idx1 {
		t.Fatalf("索引文件替换后应重新解析")
	}
	versions := idx3.Entries["nginx"]
	if len(versions) != 1 || versions[0].Version != "1.1.0" {
		t.Fatalf("刷新后索引版本不符: %+v", versions)
	}
}
