package sysconf

import (
	"context"
	"slices"
)

// ConfigMenu 对应原实现的 cn.kuboard.systemconfig.config.ConfigMenu。
//
// disabledResources 是「被隐藏的 K8s 资源」清单（key 形如 "apiGroup/resource"），
// 由 SystemConfigLoader 首次启动时写入默认值 —— 这份默认值决定了
// 菜单里哪些 K8s 资源默认是隐藏的（实测原版隐藏 21 个）。
type ConfigMenu struct {
	DisabledResources []string           `json:"disabledResources"`
	ResourceList      []MenuResourceItem `json:"resourceList"`
}

// MenuResourceItem 是 ConfigMenu 里的资源描述。
type MenuResourceItem struct {
	APIGroup     string `json:"apiGroup"`
	Resource     string `json:"resource"`
	Namespaced   bool   `json:"namespaced"`
	CoreResource bool   `json:"coreResource"`
}

// DefaultDisabledResources 返回原实现 SystemConfigLoader 写入的默认隐藏清单。
//
// ⚠️ 顺序与内容都与原版一致（集合语义，顺序无关）。
func DefaultDisabledResources() []string {
	return []string{
		"node.k8s.io/runtimeclasses",
		"snapshot.storage.k8s.io/volumesnapshotclasses",
		"snapshot.storage.k8s.io/volumesnapshots",
		"storage.k8s.io/csidrivers",
		"storage.k8s.io/csinodes",
		"storage.k8s.io/csistoragecapacities",
		"storage.k8s.io/volumeattachments",
		"discovery.k8s.io/endpointslices",
		"coordination.k8s.io/leases",
		"scheduling.k8s.io/priorityclasses",
		"policy/poddisruptionbudgets",
		"admissionregistration.k8s.io/mutatingwebhookconfigurations",
		"admissionregistration.k8s.io/validatingwebhookconfigurations",
		"admissionregistration.k8s.io/validatingadmissionpolicies",
		"admissionregistration.k8s.io/validatingadmissionpolicybindings",
		"resource.k8s.io/resourceclaims",
		"resource.k8s.io/resourceclaimtemplates",
		"resource.k8s.io/resourceslices",
		"resource.k8s.io/podschedulingreadiness",
		"flowcontrol.apiserver.k8s.io/flowschemas",
		"flowcontrol.apiserver.k8s.io/prioritylevelconfigurations",
	}
}

// DefaultConfigMenu 返回默认菜单配置。
func DefaultConfigMenu() *ConfigMenu {
	return mustDecodeDefaults(&ConfigMenu{}, menuPreseed, menuNullGuards)
}

// menuPreseed 解码前填复合默认值：默认隐藏清单 + new ArrayList<>() 形态的空资源表。
func menuPreseed(c *ConfigMenu) {
	if c.DisabledResources == nil {
		c.DisabledResources = DefaultDisabledResources()
	}
	if c.ResourceList == nil {
		c.ResourceList = []MenuResourceItem{}
	}
}

// menuNullGuards 保持原 LoadConfigMenu 的防御：disabledResources 显式 null ⇒ 复原默认。
func menuNullGuards(c *ConfigMenu) {
	if c.DisabledResources == nil {
		c.DisabledResources = DefaultDisabledResources()
	}
}

// LoadConfigMenu 读取菜单配置；未配置时返回默认值（并落库）。
func (s *Store) LoadConfigMenu() *ConfigMenu {
	v, err := s.menuObj.Load().load(context.Background(), "ConfigMenu")
	if err != nil || v == nil {
		return DefaultConfigMenu()
	}
	return v
}

func (s *Store) loadConfigMenu(context.Context) (*ConfigMenu, error) {
	cfg := &ConfigMenu{}
	ok, err := loadSystemConfig(s, "ConfigMenu", cfg, menuPreseed, menuNullGuards)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return cfg, nil
}

// IsResourceDisabled 判断某个资源键是否在隐藏清单里。
func (c *ConfigMenu) IsResourceDisabled(key string) bool {
	return slices.Contains(c.DisabledResources, key)
}

// ResetAll 对应原实现 applyDisabledResources 里的 resetAll：
// 清单为空 ⇒ 不隐藏任何资源。
func (c *ConfigMenu) ResetAll() bool {
	return len(c.DisabledResources) == 0
}
