package service

// 集群非敏感配置更新（对齐上游 Kuboard v4.3.7.1 新增的
// PUT /api/cluster.kuboard.cn/v4/cluster/{uid}/config）。
//
// 上游语义（cn.kuboard.cluster.ClusterService#updateClusterConfig 反编译取证）：
//
//	· 集群不存在 ⇒ 404 "集群 {uid} 不存在"
//	· 只改**非敏感**配置：description / timeZone / serviceNodePortRange；
//	  **不碰导入凭据**、**不探活 apiserver**。
//	· description：null ⇒ 不改；给值 ⇒ 覆盖。
//	· timeZone：null ⇒ 不改；给空串 ⇒ 落默认时区（Asia/Shanghai，对齐上游
//	  defaultTimeZone）；给值 ⇒ 覆盖。
//	· serviceNodePortRange：**总是**被写（null/空 ⇒ 落 NULL，表示用 K8s 默认
//	  30000-32767）；非空 ⇒ 覆盖（格式 "<min>-<max>"）。
//	· 实际影响行数 = 0 ⇒ 409 "更新集群配置失败"
//	· 成功 ⇒ data = uid（字符串）

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/yi-nology/kubuddy-service/model/cluster"
	"github.com/yi-nology/kubuddy-service/pkg/db"
	"github.com/yi-nology/kubuddy-service/pkg/problem"
	"github.com/yi-nology/kubuddy-service/pkg/response"
)

func init() {
	Register("ClusterController.updateClusterConfig", func(ctx context.Context, c *app.RequestContext, req any) {
		Current().updateClusterConfig(ctx, c, req)
	})
}

// updateClusterConfig 实现 PUT /api/cluster.kuboard.cn/v4/cluster/{uid}/config。
func (s *Services) updateClusterConfig(ctx context.Context, c *app.RequestContext, req any) {
	r, ok := req.(*cluster.ClusterControllerUpdateClusterConfigReq)
	if !ok {
		response.Fail(c, http.StatusBadRequest, "请求参数缺失")
		return
	}

	// 请求体是 KuboardClusterConfigUpdate（生成器未把它绑进 req 结构体 ⇒ 读原始体）。
	body, ok := decodeClusterConfigBody(c.Request.Body())
	if !ok {
		// 上游 @RequestBody 读不出来 ⇒ HttpMessageNotReadableException ⇒ 400 ProblemDetail
		// （与仓内 PUT /cluster/{uid} 的处理同款，见 biz/service/cluster_extra.go）。
		problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
		return
	}

	var row db.TableCluster
	if err := s.DB.Where("id = ?", r.UID).First(&row).Error; err != nil {
		// 上游 KbAssert.Exists（cn/kuboard/utils/KbAssert.java:9-27）**忽略传入的
		// message**，改用 "{apiVersion}/{kind}/{name} is not found." 格式
		// （cluster 参数为 null ⇒ 不带集群段）⇒ 这里必须逐字同形。
		response.Fail(c, http.StatusNotFound, "cluster.kuboard.cn/v4/Cluster/"+r.UID+" is not found.")
		return
	}

	updates := map[string]any{}
	if desc, has := body["description"]; has {
		if desc != nil {
			sv, sok := desc.(string)
			if !sok {
				problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
				return
			}
			updates["description"] = sv
		}
	}
	if tz, has := body["timeZone"]; has {
		if tz != nil {
			sv, sok := tz.(string)
			if !sok {
				problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
				return
			}
			if strings.TrimSpace(sv) == "" {
				updates["time_zone"] = defaultClusterTimeZone
			} else {
				updates["time_zone"] = sv
			}
		}
	}
	// service_node_port_range 总是被写（上游语义：空 ⇒ NULL ⇒ 用 K8s 默认区间）。
	if pr, has := body["serviceNodePortRange"]; has && pr != nil {
		sv, sok := pr.(string)
		if !sok {
			problem.Write(c, http.StatusBadRequest, "Bad Request", "Failed to read request")
			return
		}
		if strings.TrimSpace(sv) == "" {
			updates["service_node_port_range"] = nil
		} else {
			updates["service_node_port_range"] = sv
		}
	} else {
		updates["service_node_port_range"] = nil
	}

	res := s.DB.Model(&db.TableCluster{}).Where("id = ?", r.UID).Updates(updates)
	if res.Error != nil {
		response.Fail(c, http.StatusInternalServerError, "更新集群配置失败")
		return
	}
	if res.RowsAffected == 0 {
		response.Fail(c, http.StatusConflict, "更新集群配置失败")
		return
	}
	response.OK(c, r.UID)
}

// decodeClusterConfigBody 解析请求体（字段语义见文件头注释）。
//
// body 为空 ⇒ ok=false（上游 @RequestBody 必填 ⇒ 400）。
func decodeClusterConfigBody(raw []byte) (map[string]any, bool) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, false
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, false
	}
	if out == nil {
		return nil, false
	}
	return out, true
}
