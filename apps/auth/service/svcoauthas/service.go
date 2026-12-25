// Package svcoauthas 是 MCP 用户委托授权的 IAM 侧领域服务（auth 模块内复用：
// 个人中心管理 API、T7/T12 的同意写 grant / 换码刷新准入 / 撤销）。
//
// 所有权边界（V1 设计 §0 / §关键逻辑）：
//   - grant / grant_request / scope / 订阅由本包（IAM 业务）写；
//   - auth_code / access_token / refresh_token / cimd_client 由 oauthas storage 适配层写，
//     本包只在撤销路径按「协议族」翻转 refresh.active / 删除 access 存根（与设计一致：
//     撤销与轮换同事务互斥，撤销方负责把同 grant 的刷新族置 disable 并失效 access session）。
//
// 本包不 import gin / pkg/identity（身份走 DTO 的 Operator，service 只收 context.Context）。
package svcoauthas

import (
	"context"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
)

// Service 是授权管理领域服务。db 为可注入的 DBGetter（默认全局 iam 库）。
type Service struct {
	db gormdao.DBGetter
}

// NewService 构造授权管理服务；db 为 nil 时使用全局 iam 库。
func NewService(db gormdao.DBGetter) *Service {
	if db == nil {
		db = dbclient.IamDB
	}
	return &Service{db: db}
}

func (s *Service) getter() gormdao.DBGetter {
	if s == nil || s.db == nil {
		return dbclient.IamDB
	}
	return s.db
}

func (s *Service) daoOpts() []dao.DaoOption {
	return []dao.DaoOption{dao.WithDBGetter(s.getter())}
}

// txGetter 把调用方事务包装成 DBGetter：DAO 与本包内的查询都落在同一事务上。
func txGetter(tx *gorm.DB) gormdao.DBGetter {
	return func(ctx context.Context) *gorm.DB { return tx.WithContext(ctx) }
}

func txDaoOpts(tx *gorm.DB) []dao.DaoOption {
	return []dao.DaoOption{dao.WithDBGetter(txGetter(tx))}
}

// withTransaction 在全局 iam 库上开一个事务执行 fn。
func (s *Service) withTransaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	db := s.getter()(ctx)
	if db == nil {
		return gorm.ErrInvalidDB
	}
	return db.Transaction(fn)
}

func (s *Service) grantDao(opts ...dao.DaoOption) *dao.OAuthGrantDao {
	return dao.NewOAuthGrantDao(opts...)
}

func (s *Service) grantRequestDao(opts ...dao.DaoOption) *dao.OAuthGrantRequestDao {
	return dao.NewOAuthGrantRequestDao(opts...)
}

func (s *Service) resourceDao(opts ...dao.DaoOption) *dao.APIResourceDao {
	return dao.NewAPIResourceDao(opts...)
}

func (s *Service) scopeDao(opts ...dao.DaoOption) *dao.APIResourceScopeDao {
	return dao.NewAPIResourceScopeDao(opts...)
}

func (s *Service) subscriptionDao(opts ...dao.DaoOption) *dao.TenantAPIResourceDao {
	return dao.NewTenantAPIResourceDao(opts...)
}

func (s *Service) userDao(opts ...dao.DaoOption) *dao.UserDao {
	return dao.NewUserDao(opts...)
}
