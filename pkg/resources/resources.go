// Package resources 打包原系统的静态资源（菜单定义等）。
//
// 原实现把这些文件放在 classpath 的 /menu.yaml、/menu-k8s.yaml，
// 由 ConfigMenuService / LoginServiceMenuLoader 读取。
// 这里用 go:embed 等价实现。
package resources

import (
	"embed"
	"fmt"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed menu/menu.yaml menu/menu-k8s.yaml
var files embed.FS

// Menu 读取菜单定义（menu.yaml）。
func Menu() ([]byte, error) {
	return files.ReadFile("menu/menu.yaml")
}

// MenuK8s 读取 K8s 资源目录（menu-k8s.yaml）。
func MenuK8s() ([]byte, error) {
	return files.ReadFile("menu/menu-k8s.yaml")
}

var (
	menuOnce sync.Once
	menuData []byte
	menuErr  error
)

// MenuCached 返回缓存的 menu.yaml 内容。
func MenuCached() ([]byte, error) {
	menuOnce.Do(func() {
		menuData, menuErr = Menu()
	})
	return menuData, menuErr
}

// MenuNode 是 menu.yaml 的一���节点。
//
// ⚠️ 字段名与 yaml 键一一对应（gopkg.in/yaml.v3 默认小写匹配，这里显式标注）。
type MenuNode struct {
	Path      string     `yaml:"path"`
	Name      string     `yaml:"name"`
	Component string     `yaml:"component"`
	Auth      *MenuAuth  `yaml:"auth"`
	Meta      *MenuMeta  `yaml:"meta"`
	Children  []MenuNode `yaml:"children"`
}

// MenuAuth 是菜单节点上的授权声明。
type MenuAuth struct {
	ScopeType string `yaml:"scopeType"`
	APIGroup  string `yaml:"apiGroup"`
	Resource  string `yaml:"resource"`
	Verb      string `yaml:"verb"`
}

// MenuMeta 是菜单节点的元信息。
type MenuMeta struct {
	Icon        string `yaml:"icon"`
	Svgicon     string `yaml:"svgicon"`
	Title       string `yaml:"title"`
	TitleEn     string `yaml:"titleEn"`
	ActiveMenu  string `yaml:"activeMenu"`
	IsHide      bool   `yaml:"isHide"`
	IsFull      bool   `yaml:"isFull"`
	IsAffix     bool   `yaml:"isAffix"`
	IsKeepAlive bool   `yaml:"isKeepAlive"`
	Disableable bool   `yaml:"disableable"`
}

// menuFile 对应 menu.yaml 的顶层结构。
type menuFile struct {
	Code int        `yaml:"code"`
	Msg  string     `yaml:"msg"`
	Data []MenuNode `yaml:"data"`
}

// LoadMenu 解析 menu.yaml。
func LoadMenu() ([]MenuNode, error) {
	buf, err := MenuCached()
	if err != nil {
		return nil, err
	}
	var f menuFile
	if err := yaml.Unmarshal(buf, &f); err != nil {
		return nil, fmt.Errorf("解析 menu.yaml: %w", err)
	}
	return f.Data, nil
}

// K8sResourceEntry 是 menu-k8s.yaml 里的一条资源定义。
type K8sResourceEntry struct {
	APIGroup       string `yaml:"apiGroup"`
	Resource       string `yaml:"resource"`
	Namespaced     bool   `yaml:"namespaced"`
	CoreResource   bool   `yaml:"coreResource"`
	Svgicon        string `yaml:"svgicon"`
	Title          string `yaml:"title"`
	TitleEn        string `yaml:"titleEn"`
	HasDetailsPage bool   `yaml:"hasDetailsPage"`
	HasEditPage    bool   `yaml:"hasEditPage"`
	HasCreatePage  bool   `yaml:"hasCreatePage"`
	// CanCreateFromYaml 在原 Java 里字段默认值是 **true**，
	// YAML 未出现该键时保留默认值 ⇒ 用指针区分「没写」与「写了 false」。
	CanCreateFromYaml     *bool `yaml:"canCreateFromYaml"`
	CanCreateFromEditPage bool  `yaml:"canCreateFromEditPage"`
}

// menuK8sFile 对应 menu-k8s.yaml 的顶层结构。
//
//	顶层只有一个键 k8sResources，其值是「菜单路径 → 资源列表」的映射。
type menuK8sFile struct {
	K8sResources map[string][]K8sResourceEntry `yaml:"k8sResources"`
}

// CanCreateFromYamlEnabled 返回「是否可以从 YAML 创建」。
//
// 原 Java 字段默认值是 true，YAML 未写该键时保留默认值。
func (e K8sResourceEntry) CanCreateFromYamlEnabled() bool {
	if e.CanCreateFromYaml == nil {
		return true
	}
	return *e.CanCreateFromYaml
}

// LoadMenuK8s 解析 menu-k8s.yaml，返回「菜单路径 → 资源列表」。
func LoadMenuK8s() (map[string][]K8sResourceEntry, error) {
	buf, err := MenuK8s()
	if err != nil {
		return nil, err
	}
	var f menuK8sFile
	if err := yaml.Unmarshal(buf, &f); err != nil {
		return nil, fmt.Errorf("解析 menu-k8s.yaml: %w", err)
	}
	if f.K8sResources == nil {
		return map[string][]K8sResourceEntry{}, nil
	}
	return f.K8sResources, nil
}
