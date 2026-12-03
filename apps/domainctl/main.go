// Command domainctl 是域名自动化后台编排进程（v3 §5.1）。
//
// 职责（IAM 侧，不含任何证书签发/私钥）：
//   - 轮询 `_iam-verify.<host>` TXT 推进 draft→verified（归属校验）；
//   - （就绪实测回执的触发可由运维/边缘工具链经同一门禁推进，见 pkg/core/domainauto/ready.go）。
//
// 运行：设置 IAM_DSN（如 postgres://...）后执行 `domainctl`；每 INTERVAL（默认 60s）跑一轮。
// 归属校验用 AuthoritativeResolver 直查权威 NS（不经递归缓存）；就绪实测探针（Prober）由部署侧注入。
package main

import (
	"context"
	"os"
	"time"

	"github.com/morehao/ark-iam/pkg/core/domainauto"
	"github.com/morehao/ark-iam/pkg/core/domainctl"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	dbgorm "github.com/morehao/golib/dbaccess/dbgorm"
	"github.com/morehao/golib/glog"
	_ "github.com/morehao/golib/glog/driver/zap"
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
	r := &domainctl.Runner{DB: db, Resolver: domainauto.AuthoritativeResolver{}}
	glog.Infof(context.Background(), "[domainctl] start, interval=%s", interval)
	for {
		ctx := context.Background()
		out, err := r.RunVerifyOnce(ctx)
		if err != nil {
			glog.Errorf(ctx, "[domainctl] RunVerifyOnce fail, err:%v", err)
		} else {
			glog.Infof(ctx, "[domainctl] verify scanned=%d advanced=%d noMatch=%d genErrors=%d", out.Scanned, out.Advanced, out.NoMatch, out.GenErrors)
		}
		if ros, rerr := r.RunReadinessOnce(ctx); rerr != nil {
			glog.Errorf(ctx, "[domainctl] RunReadinessOnce fail, err:%v", rerr)
		} else if ros.Scanned > 0 {
			glog.Infof(ctx, "[domainctl] readiness scanned=%d advanced=%d notReady=%d", ros.Scanned, ros.Advanced, ros.NotReady)
		}
		time.Sleep(interval)
	}
}

