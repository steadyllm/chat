package repository

import "context"

// IdentityOAuthTokenRepository 读写身份绑定记录上的身份源 refresh token 密文。
// 写入以「仍是读取时的值」为条件，返回 false 表示已被其他请求改写或记录已不存在。
type IdentityOAuthTokenRepository interface {
	GetUserIdentityOAuthRefreshToken(ctx context.Context, identityID uint) (string, error)
	ReplaceUserIdentityOAuthRefreshToken(ctx context.Context, identityID uint, previous string, next string) (bool, error)
	SetUserIdentityOAuthRefreshToken(ctx context.Context, identityID uint, ciphertext string) error
}
