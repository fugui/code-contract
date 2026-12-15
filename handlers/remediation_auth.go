package handlers

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	commonAuth "code-common/backend/auth"
	"code-contract/config"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	ginKeyIsRemediationToken = "is_remediation_token"
)

var remediationRateLimiter = newSlidingWindowLimiter(240, time.Minute)

// RemediationAuthGuard 双模鉴权守卫：支持分产品 X-Remediation-Token（定域衍生可信 product_id）或标准平台 JWT + ProductContextMiddleware。
func RemediationAuthGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 1. 严禁在 URL Query 中传递整改专用 Token（通用 ?token= 已由前置 RejectQueryTokenMiddleware 拦截）
		if c.Query("remediation_token") != "" || c.Query("remediation-token") != "" || c.Query("x-remediation-token") != "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "严禁在 URL Query 参数中传递 Token，必须使用 X-Remediation-Token 或 Authorization 标头",
			})
			return
		}

		// 2. 分产品自动化执行器 Token 路径
		remToken := strings.TrimSpace(c.GetHeader("X-Remediation-Token"))
		if remToken != "" {
			if !remediationRateLimiter.Allow(c.ClientIP()) {
				c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
					"error": "源码整改自动化接口请求过于频繁，请稍后重试",
				})
				return
			}
			if models.DB == nil {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
					"error": "数据库连接未就绪",
				})
				return
			}

			sum := sha256.Sum256([]byte(remToken))
			inputHex := hex.EncodeToString(sum[:])

			var tokens []models.ProductRemediationToken
			if err := models.DB.WithContext(c.Request.Context()).Find(&tokens).Error; err != nil {
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
					"error": "校验整改执行器凭据失败",
				})
				return
			}

			var matched *models.ProductRemediationToken
			for i := range tokens {
				storedHex := strings.TrimSpace(tokens[i].TokenSHA256)
				if len(storedHex) != len(inputHex) {
					continue
				}
				if subtle.ConstantTimeCompare([]byte(inputHex), []byte(storedHex)) == 1 {
					matched = &tokens[i]
				}
			}

			if matched == nil {
				if len(tokens) == 0 {
					c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
						"error": "整改执行器机器凭据未配置或已吊销",
					})
					return
				}
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
					"error": "无效的整改执行器机器凭据",
				})
				return
			}

			// 直接由 Token 归属派生可信 product_id，完全忽略客户端伪造的 X-Product-Id
			SetProductID(c, matched.ProductID)
			c.Set(ginKeyIsRemediationToken, true)
			c.Set("operator", "remediation_executor")
			c.Set("user_id", uint(0))
			c.Set("user_name", "remediation_executor")
			c.Next()
			return
		}

		// 3. 标准平台用户 JWT 路径（AuthMiddleware 内部会调用 c.Next() 推进后续链，由紧随其后的 RemediationProductContextMiddleware 完成产品域解析）
		authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "未提供认证凭据：需要 Authorization Bearer JWT 或 X-Remediation-Token 请求头",
			})
			return
		}

		c.Set(ginKeyIsRemediationToken, false)
		commonAuth.AuthMiddleware(commonAuth.AuthConfig{
			JWTSecretGetter: func() string { return config.AppConfig.Auth.JWTSecret },
			DB:              models.DB,
			PreloadAssocs:   []string{"Department"},
		})(c)
	}
}

// RemediationProductContextMiddleware 为 JWT 请求解析并注入产品域上下文；自动化执行器 Token 请求已由守卫注入可信 product_id。
func RemediationProductContextMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if isRemediationExecutorRequest(c) {
			c.Next()
			return
		}
		pid, ok := resolveProductContext(c)
		if !ok {
			return
		}
		SetProductID(c, pid)
		c.Next()
	}
}

func isRemediationExecutorRequest(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(ginKeyIsRemediationToken)
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

// isUserRepoRemediationOwner 仅沿计划的责任元素取当前有效负责人，禁止通过同仓其他绑定授权。
func isUserRepoRemediationOwner(db *gorm.DB, productID uint, plan models.RemediationPlan, userID uint) bool {
	if db == nil || userID == 0 || plan.ProductID != productID || plan.ResponsibilityElementID == 0 {
		return false
	}
	snap, err := topology.LoadProductArchSnapshot(db, productID)
	if err != nil {
		return false
	}
	owner := snap.EffectiveOwnerID(plan.ResponsibilityElementID)
	return owner != nil && *owner == userID
}
