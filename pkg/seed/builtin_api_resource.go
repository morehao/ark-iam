package seed

import (
	"context"
	"errors"

	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// builtinAPIResourceDefs 内置 app-less API 资源定义（唯一事实源）。
//
// 两行都是 app_id 为空串的租户域 API 资源：只做 scope 授权，不绑定应用准入；
// app_id 为空串的资源只能由内置种子写入，平台 API 不得创建新的 app-less 资源。
var builtinAPIResourceDefs = []struct {
	Audience string
	Name     string
}{
	{Audience: model.SeedBuiltinAPIResourceAudienceRPAPI, Name: model.SeedBuiltinAPIResourceNameRPAPI},
	{Audience: model.SeedBuiltinAPIResourceAudienceIAMExchange, Name: model.SeedBuiltinAPIResourceNameIAMExchange},
}

// seedBuiltinAPIResources 写入内置 app-less API 资源（Bootstrap 第 12 步，L1 首次引导）。
// 按 audience 认行：已存在（含软删）即跳过，不覆盖运维对 name/status 的调整。
func seedBuiltinAPIResources(ctx context.Context, db *gorm.DB, rep *Report) error {
	for _, def := range builtinAPIResourceDefs {
		var existing model.APIResourceEntity
		err := db.WithContext(ctx).Unscoped().Where("audience = ?", def.Audience).Take(&existing).Error
		if err == nil {
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		entity := &model.APIResourceEntity{
			AppID:    "",
			Audience: def.Audience,
			Name:     def.Name,
			Status:   model.APIResourceStatusEnable,
		}
		if err := db.WithContext(ctx).Create(entity).Error; err != nil {
			return err
		}
		rep.created(model.TableNameAPIResource, def.Audience)
	}
	return nil
}
