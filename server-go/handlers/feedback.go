package handlers

import (
	"context"
	"net/http"

	"bbflow-server/db"

	"github.com/gin-gonic/gin"
)

type FeedbackRequest struct {
	Type    string `json:"type"` // "feature" or "feedback"
	Content string `json:"content"`
	Contact string `json:"contact"`
}

func PostFeedback(c *gin.Context) {
	var req FeedbackRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	openid := c.GetString("openid")
	if openid == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	if req.Content == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请填写反馈内容"})
		return
	}

	_, err := db.Pool.Exec(context.Background(), `
		INSERT INTO feedbacks (user_id, type, content, contact) VALUES ($1, $2, $3, $4)
	`, openid, req.Type, req.Content, req.Contact)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save feedback"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "提交成功"})
}
