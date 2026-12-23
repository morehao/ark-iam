// Command ensureapiresources 是服务账号 P0 的运维一次性命令（`make ensure-api-resources`）：
// 按固定 audience 幂等 upsert 两行内置 app-less API 资源（rpapi / iam_exchange）。
//
// 为什么需要它：pkg/seed 的 L1 引导对已初始化库永久自锁，不会自动补内置资源；
// 已初始化但没有 rpapi 的库由本命令补齐（design §上线与回滚方案「数据与内置资源」）。
// 它不是启动流程的一部分，也不通过平台 API 创建 app-less 资源。
//
// 用法：
//
//	go run ./pkg/cmd/ensureapiresources
//	make ensure-api-resources
//	APP_CONFIG_PATH=/path/to/config.yaml go run ./pkg/cmd/ensureapiresources
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/dbgorm"
	_ "github.com/morehao/golib/dbaccess/dbgorm/driver/postgres"
	_ "github.com/morehao/golib/glog/driver/zap"
	"github.com/morehao/golib/gutil"
	"gorm.io/gorm"
)

type ensureResult struct {
	Created   int
	Updated   int
	Unchanged int
}

// 内置 app-less API 资源（与 pkg/seed.builtinAPIResourceDefs 同一份固定值；
// 测试断言两处一致）。
var builtinAPIResourceDefs = []struct {
	Audience string
	Name     string
}{
	{Audience: model.SeedBuiltinAPIResourceAudienceRPAPI, Name: model.SeedBuiltinAPIResourceNameRPAPI},
	{Audience: model.SeedBuiltinAPIResourceAudienceIAMExchange, Name: model.SeedBuiltinAPIResourceNameIAMExchange},
}

// ensureAPIResources 在一个事务里按 audience upsert 两行内置资源：app_id=”、status='enable'。
// 已存在且已是目标状态 → unchanged（幂等）；缺 → 新建；已存在但偏离目标 → 收敛。
// 任何一步失败整体回滚，重跑即可恢复。
func ensureAPIResources(ctx context.Context, db *gorm.DB) (ensureResult, error) {
	var result ensureResult
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, def := range builtinAPIResourceDefs {
			var all []model.APIResourceEntity
			if err := tx.Unscoped().Where("audience = ?", def.Audience).Find(&all).Error; err != nil {
				return err
			}
			if len(all) == 0 {
				entity := &model.APIResourceEntity{
					AppID:    "",
					Audience: def.Audience,
					Name:     def.Name,
					Status:   model.APIResourceStatusEnable,
				}
				if err := tx.Create(entity).Error; err != nil {
					return err
				}
				result.Created++
				continue
			}
			// audience 全表唯一（含软删行）：若只找到软删行，不能复活，直接报错交给运维。
			active := make([]model.APIResourceEntity, 0, len(all))
			for _, row := range all {
				if !row.DeletedAt.Valid {
					active = append(active, row)
				}
			}
			if len(active) == 0 {
				return fmt.Errorf("audience %q 只有软删行：audience 永久占用，不自动恢复（需人工数据修复）", def.Audience)
			}
			row := active[0]
			if row.AppID == "" && row.Status == model.APIResourceStatusEnable {
				result.Unchanged++
				continue
			}
			updates := &model.APIResourceEntity{AppID: "", Status: model.APIResourceStatusEnable}
			if row.Name == "" {
				updates.Name = def.Name
				if err := tx.Model(&model.APIResourceEntity{}).Where("id = ?", row.ID).
					Select("app_id", "status", "name").Updates(updates).Error; err != nil {
					return err
				}
			} else if err := tx.Model(&model.APIResourceEntity{}).Where("id = ?", row.ID).
				Select("app_id", "status").Updates(updates).Error; err != nil {
				return err
			}
			result.Updated++
		}
		return nil
	})
	if err != nil {
		return ensureResult{}, err
	}
	return result, nil
}

func resolveConfigPath(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if v := os.Getenv("APP_CONFIG_PATH"); v != "" {
		return v
	}
	for _, p := range []string{
		filepath.Join("apps", "tenantadmin", "config", "config.yaml"),
		filepath.Join("apps", "gateway", "config", "config.yaml"),
		filepath.Join("config", "config.yaml"),
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return filepath.Join("apps", "tenantadmin", "config", "config.yaml")
}

func openDBFromConfig(path string) (*gorm.DB, error) {
	var cfg pkgconfig.Config
	gutil.LoadYamlConfig(path, &cfg)
	if len(cfg.DBConfigs) == 0 {
		return nil, errors.New("no db_configs in config")
	}
	chosen := cfg.DBConfigs[0]
	for _, c := range cfg.DBConfigs {
		if c.Service == "iam" {
			chosen = c
			break
		}
	}
	return dbgorm.New(&chosen)
}

func main() {
	configPath := ""
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "-config" && i+1 < len(os.Args) {
			configPath = os.Args[i+1]
		}
	}
	cfgPath := resolveConfigPath(configPath)
	db, err := openDBFromConfig(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ensure-api-resources: open db fail: %v\n", err)
		os.Exit(1)
	}
	if sqlDB, err := db.DB(); err == nil {
		defer func() { _ = sqlDB.Close() }()
	}
	res, err := ensureAPIResources(context.Background(), db)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ensure-api-resources: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("ensure-api-resources: created=%d updated=%d unchanged=%d\n", res.Created, res.Updated, res.Unchanged)
}
