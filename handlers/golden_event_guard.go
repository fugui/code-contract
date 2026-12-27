package handlers

import (
	"context"
	"errors"
	"net/http"

	commonAuth "code-common/backend/auth"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/mutation"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func mutationActorFromContext(uc *commonAuth.UserContext) mutation.Actor {
	if uc == nil {
		return mutation.Actor{}
	}
	return mutation.Actor{
		UserID:  uc.UserID,
		IsAdmin: isCurrentUserAdmin(uc),
	}
}

func canManageGoldenSuiteActiveItems(ctx context.Context, db *gorm.DB, archProcID uint64, uc *commonAuth.UserContext) bool {
	return mutation.CanManageGoldenSuiteActiveItems(ctx, db, archProcID, mutationActorFromContext(uc))
}

func eventReject(c *gin.Context, err error) {
	if errors.Is(err, mutation.ErrGoldenChanged) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, mutation.ErrGoldenForbidden) {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}
	var httpErr *mutation.HTTPServiceError
	if errors.As(err, &httpErr) {
		if httpErr.Code != "" {
			c.JSON(httpErr.Status, gin.H{"code": httpErr.Code, "error": httpErr.Message})
			return
		}
		c.JSON(httpErr.Status, gin.H{"error": httpErr.Message})
		return
	}
	var e *diff.EventInjectionValidationError
	if errors.As(err, &e) {
		c.JSON(e.HTTPStatus, e)
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}
