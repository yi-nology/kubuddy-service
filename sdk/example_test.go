package sdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/yi-nology/kubuddy-service/sdk"
)

func ExampleNewClient() {
	cli, err := sdk.NewClient(
		sdk.WithBaseURL("http://kubuddy:9090"),
		sdk.WithAccessKey("AK", "SK"),
		sdk.WithOpsBaseURL("http://kubuddy:19095"),
		sdk.WithTimeout(10*time.Second),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(cli.BaseURL(), cli.OpsBaseURL())
}

func ExampleClient_ListClusters() {
	cli, err := sdk.NewClient(
		sdk.WithBaseURL("http://kubuddy:9090"),
		sdk.WithAccessKey("AK", "SK"),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	page, err := cli.ListClusters(ctx, sdk.ClusterListQuery{PageNum: 1, PageSize: 20, HealthStatus: "ready"})
	if err != nil {
		if apiErr, ok := errors.AsType[*sdk.APIError](err); ok {
			fmt.Println(apiErr.StatusCode, apiErr.Message, apiErr.RequestID)
		}
		return
	}
	for _, cl := range page.List {
		fmt.Println(cl.Metadata.UID, cl.Metadata.Name, cl.Status.Status)
	}
}

func ExampleClient_IterAuditEvents() {
	cli, err := sdk.NewClient(
		sdk.WithBaseURL("http://kubuddy:9090"),
		sdk.WithOpsBaseURL("http://kubuddy:19095"),
		sdk.WithAccessKey("AK", "SK"),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	ctx := context.Background()
	_ = cli.IterAuditEvents(ctx, sdk.AuditQuery{
		StartTime: "2026-12-01T00:00:00Z",
		EndTime:   "2026-12-02T00:00:00Z",
		Limit:     500,
	}, func(ev sdk.AuditEvent) error {
		fmt.Println(ev.EventID, ev.UserName, ev.RequestURI)
		return nil
	})
}

func ExampleClient_Do() {
	cli, err := sdk.NewClient(
		sdk.WithBaseURL("http://kubuddy:9090"),
		sdk.WithAccessKey("AK", "SK"),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	resp, err := cli.Do(context.Background(), http.MethodGet, "/api/k8s.kuboard.cn/v4/list-nodes", nil, nil)
	if err != nil {
		fmt.Println(err)
		return
	}
	var out map[string]any
	_ = json.Unmarshal(resp.Body, &out)
	fmt.Println(len(out))
}
