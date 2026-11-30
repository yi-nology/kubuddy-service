package main

import (
	"fmt"
	"os"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yi-nology/kubuddy-service/pkg/authz"
)

func main() {
	dsn := os.Getenv("DB_URL")
	d, err := gorm.Open(mysql.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Info)})
	if err != nil {
		panic(err)
	}
	uid := os.Getenv("PROBE_UID")
	a, err := authz.LoadAuthority(d, uid)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Kuboard authorities: %#v\n", a.Kuboard)
	fmt.Printf("Cluster authorities: %#v\n", a.Cluster)
	fmt.Printf("Namespace authorities: %#v\n", a.Namespace)
	for _, p := range []string{
		"/api/auth.kuboard.cn/v4/user-group",
		"/api/audit.kuboard.cn/v4/audit-event",
		"/api/auth.kuboard.cn/v4/authority-option",
		"/api/cluster.kuboard.cn/v4/cluster",
	} {
		res, err := authz.AnalyzeK8sApi("GET", p)
		if err != nil {
			fmt.Printf("%s => analyzer err %v\n", p, err)
			continue
		}
		fmt.Printf("%s => group=%q resource=%q scopeType=%q verb=%q key=%q acceptable=%v => evaluate=%v\n",
			p, res.Group, res.Resource, res.ScopeType, res.Verb, res.Key(), res.Acceptable, a.Evaluate(res))
	}
}
