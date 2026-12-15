package service

// 本文件钉住「REST 面与 RPC 面共用同一业务核」的**零漂移**性质（issue #14 判据 5）。
//
// 断言口径：**逐字节相等**——REST handler 写出的响应体元素与业务核返回的载荷
// 必须是同一段 JSON（不只是字段等价）⇒ 抽核若改了字段序/缺省语义 ⇒ 本用例红。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"testing"

	"gorm.io/gorm"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/config"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/sysconf"
)

// rpcqServices 造一个带系统配置存储的服务集合（详情面要读系统配置）。
func rpcqServices(d *gorm.DB) *Services {
	return &Services{DB: d, Cfg: &config.Config{}, Conf: sysconf.New(d)}
}

// rpcqJSON 序列化载荷（与 pkg/response.writeEnvelope 同口径：Encoder +
// SetEscapeHTML(false)，避免 json.Marshal 把 & 重新转义成 \u0026）。
func rpcqJSON(t *testing.T, v any) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	return string(bytes.TrimRight(buf.Bytes(), "\n"))
}

// rpcqTSPattern 匹配载荷里的 ISO 时间戳。
//
// ⚠ 详情载荷里的 cachedRowsUpdatedAt 取自 time.Now() ⇒ REST 面与业务核两次调用
// 落在不同时刻 ⇒ 值必然差几毫秒。⇒ 比较前把时间戳归一（**只**归一时间戳，
// 其余内容仍逐字节相等）。
var rpcqTSPattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d+\+\d{2}:\d{2}`)

// rpcqNormalizeTS 把载荷里的时间戳归一（便于逐字节比较）。
func rpcqNormalizeTS(s string) string {
	return rpcqTSPattern.ReplaceAllString(s, "<TS>")
}

// rpcqEnvelope 是 REST 面的响应信封（KuboardResponse）。
type rpcqEnvelope struct {
	Code int `json:"code"`
	Data struct {
		List     []json.RawMessage `json:"list"`
		PageNum  int64             `json:"pageNum"`
		PageSize int64             `json:"pageSize"`
		Total    int64             `json:"total"`
	} `json:"data"`
}

// TestListClustersCore_ParityWithREST 列表面：REST 响应体与业务核逐字节相等。
func TestListClustersCore_ParityWithREST(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	fixInsertCluster(t, d, "c1", "alpha", "https://api.alpha:6443")
	fixInsertCluster(t, d, "c2", "beta", "https://api.beta:6443")
	s := rpcqServices(d)

	c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster/")
	s.listClusters(context.Background(), c, &cluster.ClusterControllerListClustersReq{PageNum: 1, PageSize: 10})
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("REST 状态码 = %d，期望 200；body=%s", c.Response.StatusCode(), c.Response.Body())
	}
	var env rpcqEnvelope
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析 REST 响应失败: %v；body=%s", err, c.Response.Body())
	}

	res, err := s.ListClustersCore(ClusterListQuery{PageNum: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("业务核失败: %v", err)
	}
	if env.Data.Total != res.Total || env.Data.PageNum != res.PageNum || env.Data.PageSize != res.PageSize {
		t.Fatalf("分页信封漂移: REST=(total=%d,pageNum=%d,pageSize=%d) 核=(total=%d,pageNum=%d,pageSize=%d)",
			env.Data.Total, env.Data.PageNum, env.Data.PageSize,
			res.Total, res.PageNum, res.PageSize)
	}
	if len(env.Data.List) != len(res.List) {
		t.Fatalf("列表长度漂移: REST=%d 核=%d", len(env.Data.List), len(res.List))
	}
	for i := range res.List {
		want := rpcqJSON(t, res.List[i].Payload)
		if got := string(env.Data.List[i]); got != want {
			t.Fatalf("第 %d 项载荷漂移:\n REST=%s\n 核  =%s", i, got, want)
		}
	}
}

// TestGetClusterCore_ParityWithREST 详情面：REST 响应体与业务核逐字节相等。
func TestGetClusterCore_ParityWithREST(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{}, &db.TableClusterSyncTask{})
	fixInsertCluster(t, d, "c1", "alpha", "https://api.alpha:6443")
	s := rpcqServices(d)

	c := newFixCtx(http.MethodGet, "/api/cluster.kuboard.cn/v4/cluster/c1")
	s.getClusterByUid(context.Background(), c, &cluster.ClusterControllerGetClusterByUidReq{UID: "c1"})
	if c.Response.StatusCode() != http.StatusOK {
		t.Fatalf("REST 状态码 = %d，期望 200；body=%s", c.Response.StatusCode(), c.Response.Body())
	}
	var env struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(c.Response.Body(), &env); err != nil {
		t.Fatalf("解析 REST 响应失败: %v；body=%s", err, c.Response.Body())
	}

	item, err := s.GetClusterCore("c1")
	if err != nil {
		t.Fatalf("业务核失败: %v", err)
	}
	if got, want := rpcqNormalizeTS(string(env.Data)), rpcqNormalizeTS(rpcqJSON(t, item.Payload)); got != want {
		t.Fatalf("详情载荷漂移:\n REST=%s\n 核  =%s", got, want)
	}
}

// TestGetClusterCore_NotFound 集群不存在 ⇒ ErrClusterNotFound（REST 渲染 404）。
func TestGetClusterCore_NotFound(t *testing.T) {
	d := newFixTestDB(t)
	fixMigrate(t, d, &db.TableCluster{})
	s := rpcqServices(d)
	if _, err := s.GetClusterCore("nope"); !errors.Is(err, ErrClusterNotFound) {
		t.Fatalf("错误 = %v，期望 ErrClusterNotFound", err)
	}
}
