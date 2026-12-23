package user

import "strconv"

// IdentityOAuthRefreshTokenBinding 返回身份源 refresh token 密文的绑定上下文：
// 密文只能在原记录、原用户下解密，被拷到其他行或其他用户名下都会解密失败。
func IdentityOAuthRefreshTokenBinding(identityID uint, userID uint) string {
	return "identity_user_links.oauth_refresh_token:" +
		strconv.FormatUint(uint64(identityID), 10) + ":" +
		strconv.FormatUint(uint64(userID), 10)
}
