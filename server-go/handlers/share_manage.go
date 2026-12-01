package handlers

import (
	"context"
	"net/http"
	"strings"
	"time"

	"bbflow-server/db"
	"bbflow-server/logging"
	"bbflow-server/utils"

	"github.com/gin-gonic/gin"
)

// ListShareTokens returns all share tokens created by the current user (optionally filtered by profile_id).
func ListShareTokens(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	ctx := context.Background()
	reqProfileID := QueryProfileIDParam(c)

	var query string
	var args []interface{}
	if reqProfileID > 0 {
		query = `
			SELECT st.token, st.profile_id, COALESCE(hp.display_name, ''), COALESCE(st.remark, ''),
			       st.time_range, st.share_future_data,
			       st.expires_at, st.created_at, COALESCE(st.is_revoked, false), st.revoked_at,
			       COALESCE(st.access_count, 0), st.last_accessed_at,
			       (SELECT COUNT(*) FROM care_bindings cb WHERE cb.share_token = st.token) AS imported_count
			FROM share_tokens st
			LEFT JOIN health_profiles hp ON hp.id = st.profile_id
			WHERE st.user_id = $1 AND st.profile_id = $2
			ORDER BY st.created_at DESC`
		args = []interface{}{openid, reqProfileID}
	} else {
		query = `
			SELECT st.token, st.profile_id, COALESCE(hp.display_name, ''), COALESCE(st.remark, ''),
			       st.time_range, st.share_future_data,
			       st.expires_at, st.created_at, COALESCE(st.is_revoked, false), st.revoked_at,
			       COALESCE(st.access_count, 0), st.last_accessed_at,
			       (SELECT COUNT(*) FROM care_bindings cb WHERE cb.share_token = st.token) AS imported_count
			FROM share_tokens st
			LEFT JOIN health_profiles hp ON hp.id = st.profile_id
			WHERE st.user_id = $1
			ORDER BY st.created_at DESC`
		args = []interface{}{openid}
	}

	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to query share tokens"})
		return
	}
	defer rows.Close()

	type tokenInfo struct {
		Token          string     `json:"token"`
		ProfileID      *int       `json:"profile_id"`
		ProfileName    string     `json:"profile_name"`
		Remark         string     `json:"remark"`
		TimeRange      string     `json:"time_range"`
		ShareFuture    bool       `json:"share_future_data"`
		NeverExpires   bool       `json:"never_expires"`
		ExpiresAt      *time.Time `json:"expires_at"`
		CreatedAt      time.Time  `json:"created_at"`
		IsRevoked      bool       `json:"is_revoked"`
		RevokedAt      *time.Time `json:"revoked_at,omitempty"`
		AccessCount    int        `json:"access_count"`
		LastAccessedAt *time.Time `json:"last_accessed_at"`
		ImportedCount  int        `json:"imported_count"`
	}

	tokens := make([]tokenInfo, 0)
	for rows.Next() {
		var t tokenInfo
		if err := rows.Scan(&t.Token, &t.ProfileID, &t.ProfileName, &t.Remark, &t.TimeRange, &t.ShareFuture,
			&t.ExpiresAt, &t.CreatedAt, &t.IsRevoked, &t.RevokedAt, &t.AccessCount, &t.LastAccessedAt, &t.ImportedCount); err != nil {
			continue
		}
		t.NeverExpires = true
		if t.ExpiresAt != nil {
			ea := utils.ToCST(*t.ExpiresAt)
			t.ExpiresAt = &ea
		}
		t.CreatedAt = utils.ToCST(t.CreatedAt)
		if t.RevokedAt != nil {
			ra := utils.ToCST(*t.RevokedAt)
			t.RevokedAt = &ra
		}
		if t.LastAccessedAt != nil {
			la := utils.ToCST(*t.LastAccessedAt)
			t.LastAccessedAt = &la
		}
		tokens = append(tokens, t)
	}

	c.JSON(http.StatusOK, gin.H{"data": tokens})
}

// UpdateShareTokenRemark updates the creator's remark for a share link.
func UpdateShareTokenRemark(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	token := strings.TrimSpace(c.Param("token"))
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少分享链接标识"})
		return
	}

	var req struct {
		Remark string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误"})
		return
	}
	remark := truncateProfileText(strings.TrimSpace(req.Remark), 50)

	res, err := db.Pool.Exec(context.Background(),
		`UPDATE share_tokens SET remark = $1 WHERE token = $2 AND user_id = $3`,
		remark, token, openid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新备注失败"})
		return
	}
	if res.RowsAffected() == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "分享链接不存在"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "备注已更新",
		"remark":  remark,
	})
}

// RevokeShareToken revokes a share token and immediately removes any family care_bindings imported via it.
func RevokeShareToken(c *gin.Context) {
	log := logging.FromGin(c)
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	token := strings.TrimSpace(c.Param("token"))
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少分享链接标识"})
		return
	}

	ctx := context.Background()
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		log.Error("failed to start revoke share token tx", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "取消分享失败"})
		return
	}
	defer tx.Rollback(ctx)

	result, err := tx.Exec(ctx,
		`UPDATE share_tokens SET is_revoked = TRUE, revoked_at = NOW()
		 WHERE token = $1 AND user_id = $2 AND COALESCE(is_revoked, false) = FALSE`,
		token, openid)
	if err != nil {
		log.Error("failed to revoke share token", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "取消分享失败"})
		return
	}

	if result.RowsAffected() == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "分享链接不存在或已取消"})
		return
	}

	delRes, err := tx.Exec(ctx, `DELETE FROM care_bindings WHERE share_token = $1`, token)
	if err != nil {
		log.Error("failed to remove imported care bindings on revoke", "token", token, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "取消分享失败"})
		return
	}
	removed := delRes.RowsAffected()

	if err := tx.Commit(ctx); err != nil {
		log.Error("failed to commit revoke share token", "token", token, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "取消分享失败"})
		return
	}

	log.Info("share token revoked", "token", token, "removed_caregivers", removed)
	c.JSON(http.StatusOK, gin.H{
		"message":            "分享已取消",
		"removed_caregivers": removed,
	})
}
