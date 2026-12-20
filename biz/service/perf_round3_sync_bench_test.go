package service

import (
	"encoding/json"
	"testing"
)

func BenchmarkIncrementalItemDecode(b *testing.B) {
	item := []byte(`{
		"metadata": {
			"name": "pod-0", "namespace": "default", "uid": "uid-0",
			"resourceVersion": "12345", "creationTimestamp": "2026-01-01T00:00:00Z",
			"labels": {"app": "demo", "pod-template-hash": "abc123"},
			"annotations": {"kubectl.kubernetes.io/restartedAt": "2026-01-01T00:00:00Z"}
		},
		"spec": {
			"containers": [
				{"name": "app", "image": "nginx:1.27", "ports": [{"containerPort": 80}],
				 "env": [{"name": "MODE", "value": "prod"}, {"name": "LOG_LEVEL", "value": "info"}],
				 "resources": {"limits": {"cpu": "500m", "memory": "256Mi"}}},
				{"name": "sidecar", "image": "envoy:1.30", "ports": [{"containerPort": 15001}]}
			],
			"nodeName": "node-1", "restartPolicy": "Always"
		},
		"status": {
			"phase": "Running", "podIP": "10.0.0.5",
			"conditions": [
				{"type": "Ready", "status": "True", "lastTransitionTime": "2026-01-01T00:00:01Z"},
				{"type": "ContainersReady", "status": "True", "lastTransitionTime": "2026-01-01T00:00:01Z"}
			],
			"containerStatuses": [
				{"name": "app", "ready": true, "restartCount": 0, "state": {"running": {"startedAt": "2026-01-01T00:00:00Z"}}},
				{"name": "sidecar", "ready": true, "restartCount": 0, "state": {"running": {"startedAt": "2026-01-01T00:00:00Z"}}}
			]
		}
	}`)
	b.Run("full-map", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			var obj map[string]any
			if err := json.Unmarshal(item, &obj); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("meta-struct", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			var meta incrementalListItemMeta
			if err := json.Unmarshal(item, &meta); err != nil {
				b.Fatal(err)
			}
		}
	})
}
