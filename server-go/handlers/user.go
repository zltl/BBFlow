package handlers

import (
	"context"
	"net/http"
	"strings"

	"bbflow-server/db"

	"github.com/gin-gonic/gin"
)

type UserInfoResponse struct {
	OpenID          string `json:"openid"`
	IsAdmin         bool   `json:"is_admin"`
	DataQuota       int    `json:"data_quota"`
	OCRQuota        int    `json:"ocr_quota"`
	DataUsed        int    `json:"data_used"`
	OCRUsed         int    `json:"ocr_used"`
	QuotaIsDaily    bool   `json:"quota_is_daily"`
	DataQuotaPeriod string `json:"data_quota_period"`
	OCRQuotaPeriod  string `json:"ocr_quota_period"`
	UIMode          string `json:"ui_mode"`
	SubscribeQuota  int    `json:"subscribe_quota"`
}

func GetUserInfo(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	ctx := context.Background()

	isAdmin, err := isUserAdmin(ctx, openid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get user info"})
		return
	}

	uiMode := "standard"
	subscribeQuota := 0
	var dbMode string
	var dbQuota int
	if err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(NULLIF(ui_mode, ''), 'standard'), COALESCE(subscribe_quota, 0)
		 FROM users WHERE openid = $1`,
		openid).Scan(&dbMode, &dbQuota); err == nil {
		if dbMode == "elder" || dbMode == "standard" {
			uiMode = dbMode
		}
		subscribeQuota = dbQuota
	}

	resp := UserInfoResponse{
		OpenID:          openid,
		IsAdmin:         isAdmin,
		QuotaIsDaily:    true,
		DataQuotaPeriod: "daily",
		OCRQuotaPeriod:  "daily",
		UIMode:          uiMode,
		SubscribeQuota:  subscribeQuota,
	}

	if isAdmin {
		resp.DataQuota = AdminDailyDataQuota
		resp.OCRQuota = AdminDailyOCRQuota
	} else {
		resp.DataQuota = DefaultDailyDataQuota
		resp.OCRQuota = DefaultDailyOCRQuota
	}

	if _, used, limit, err := checkQuota(ctx, openid, "data"); err == nil {
		resp.DataUsed = used
		if limit > 0 {
			resp.DataQuota = limit
		}
	}
	if _, used, limit, err := checkQuota(ctx, openid, "ocr"); err == nil {
		resp.OCRUsed = used
		if limit > 0 {
			resp.OCRQuota = limit
		}
	}

	c.JSON(http.StatusOK, resp)
}

// UpdateUserPreferences updates user UI preferences such as ui_mode ("standard" | "elder").
func UpdateUserPreferences(c *gin.Context) {
	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req struct {
		UIMode      string `json:"ui_mode"`
		UIModeCamel string `json:"uiMode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	mode := strings.TrimSpace(req.UIMode)
	if mode == "" {
		mode = strings.TrimSpace(req.UIModeCamel)
	}
	if mode != "standard" && mode != "elder" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ui_mode 仅支持 standard 或 elder"})
		return
	}

	_, err := db.Pool.Exec(context.Background(),
		`UPDATE users SET ui_mode = $1 WHERE openid = $2`,
		mode, openid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存偏好设置失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"ui_mode": mode,
		"message": "偏好设置已更新",
	})
}
