package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/oekit/logx"
	"github.com/redis/go-redis/v9"
)

const helmUploadKey = "kubuddy:helm:upload:"

type helmUploadMeta struct {
	UserID, Name, Version string
	CreatedAt             time.Time
}

// 副本的临时目录相互独立。只共享校验过的归档和元信息，永远不从 Redis 读取文件路径。
func storeSharedChart(rdb *redis.Client, id string, item *helmUploadedChart) error {
	meta, err := json.Marshal(helmUploadMeta{
		UserID: item.userID, Name: item.name, Version: item.version, CreatedAt: item.createdAt,
	})
	if err != nil {
		return err
	}
	var data []byte
	if item.path != "" {
		data, err = os.ReadFile(item.path)
		if err != nil {
			return err
		}
		if len(data) > helmMaxChartSize {
			return errors.New("Chart 包大小超过限制")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	key := helmUploadKey + id
	_, err = rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.HSet(ctx, key, "meta", meta, "data", data)
		pipe.Expire(ctx, key, helmUploadTTL)
		return nil
	})
	return err
}

func sharedChartMeta(rdb *redis.Client, id string) (*helmUploadedChart, error) {
	ctx, cancel := runtimeRedisContext()
	defer cancel()
	data, err := rdb.HGet(ctx, helmUploadKey+id, "meta").Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var meta helmUploadMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	return &helmUploadedChart{uploadID: id, userID: meta.UserID, name: meta.Name, version: meta.Version, createdAt: meta.CreatedAt}, nil
}

// 先校验归属再拉取包体。保留本地副本用于同进程内的 Dry Run 和安装，
// 每次解析都必须先验证共享记录仍有效，已在其他副本消费的 ID 不得再次使用。
func (s *helmChartUploadStore) restoreSharedChart(rdb *redis.Client, item *helmUploadedChart) (*helmUploadedChart, error) {
	if local := s.local(item.uploadID); local != nil && local.userID == item.userID {
		return local, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	data, err := rdb.HGet(ctx, helmUploadKey+item.uploadID, "data").Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, &helmHTTPError{status: 404, message: "Chart 上传引用已过期或不存在，请重新上传"}
	}
	if err != nil || len(data) == 0 || len(data) > helmMaxChartSize {
		return nil, &helmHTTPError{status: 503, message: "无法读取共享 Chart 包"}
	}
	path, err := helmStoreUploadedChart(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing := s.items[item.uploadID]; existing != nil {
		if err := helmRemoveFile(path); err != nil {
			logx.Warn("清理重复 Chart 文件失败", "err", err)
		}
		return existing, nil
	}
	item.path = path
	s.items[item.uploadID] = item
	return item, nil
}
