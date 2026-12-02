// Command domainctl 是域名自动化后台编排进程（v3 §5.1）。
//
// 职责（IAM 侧，不含任何证书签发/私钥）：
//   - 轮询 `_iam-verify.<host>` TXT 推进 draft→verified（归属校验）；
//   - （就绪实测回执的触发可由运维/边缘工具链经同一门禁推进，见 pkg/core/domainauto/ready.go）。
//
// 运行：设置 IAM_DSN（如 postgres://...）后执行 `domainctl`；每 INTERVAL（默认 60s）跑一轮。
// 真实 DNS 直查权威 NS 由 deploy 侧注入 TXTResolver（此处用系统解析器占位，生产建议按权威 NS 定制）。
package main

import (
	"context"
	"net"
	"os"
	"time"

	"github.com/morehao/ark-iam/pkg/core/domainctl"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	dbgorm "github.com/morehao/golib/dbaccess/dbgorm"
	"github.com/morehao/golib/glog"
	_ "github.com/morehao/golib/glog/driver/zap"
	"gorm.io/gorm"
)

func main() {
	dsn := os.Getenv("IAM_DSN")
	if dsn == "" {
		panic("domainctl: IAM_DSN 未设置（需要 IAM 主库 DSN）")
	}
	db, err := dbclient.NewStore(dbgorm.Config{DSN: dsn, Service: "iam"})
	if err != nil {
		panic(err)
	}
	if err := model.AutoMigrateAll(db); err != nil {
		panic(err)
	}
	interval := 60 * time.Second
	if v := os.Getenv("INTERVAL_SECONDS"); v != "" {
		if d, e := time.ParseDuration(v + "s"); e == nil {
			interval = d
		}
	}
	r := &domainctl.Runner{DB: db, Resolver: systemResolver{}}
	glog.Infof(context.Background(), "[domainctl] start, interval=%s", interval)
	for {
		ctx := context.Background()
		out, err := r.RunVerifyOnce(ctx)
		if err != nil {
			glog.Errorf(ctx, "[domainctl] RunVerifyOnce fail, err:%v", err)
		} else {
			glog.Infof(ctx, "[domainctl] verify scanned=%d advanced=%d noMatch=%d genErrors=%d", out.Scanned, out.Advanced, out.NoMatch, out.GenErrors)
		}
		time.Sleep(interval)
	}
}

// systemResolver 使用系统解析器查 TXT（占位：生产建议注入「直查权威 NS、不经递归缓存」的实现）。
type systemResolver struct{}

func (systemResolver) LookupTXT(ctx context.Context, recordName string) ([]string, error) {
	return net.LookupTXT(recordName)
}

var _ = gorm.ErrRecordNotFound
