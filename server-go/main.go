package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"bbflow-server/config"
	"bbflow-server/db"
	"bbflow-server/handlers"
	"bbflow-server/logging"
	"bbflow-server/middleware"
	"bbflow-server/reminder"

	"github.com/gin-gonic/gin"
)

func main() {
	// Load configuration
	config.Load()

	// Initialize structured logging
	logging.Init(config.AppConfig.LogLevel)

	// Initialize database
	if err := db.Init(); err != nil {
		slog.Error("failed to initialize database", "error", err)
		panic(err)
	}
	defer db.Close()

	schedulerCtx, schedulerCancel := context.WithCancel(context.Background())
	defer schedulerCancel()
	reminder.StartScheduler(schedulerCtx)

	// Setup Gin
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(middleware.CORS())
	r.Use(middleware.RequestID())
	r.Use(middleware.RequestLogging())

	// Health check
	r.GET("/", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok", "message": "BBFlow Server is running"})
	})
	r.GET("/health", func(c *gin.Context) {
		status := "ok"
		dbOk := true
		if err := db.Pool.Ping(context.Background()); err != nil {
			status = "degraded"
			dbOk = false
		}
		c.JSON(200, gin.H{"status": status, "database": dbOk})
	})

	// Serve static files (admin page)
	r.Static("/static", "./static")

	registerAPIRoutes(r)

	// Start server with graceful shutdown
	addr := fmt.Sprintf(":%d", config.AppConfig.Port)
	srv := &http.Server{Addr: addr, Handler: r}

	go func() {
		slog.Info("server starting", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	slog.Info("shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("server forced to shutdown", "error", err)
	}
	slog.Info("server stopped")
}

func registerAPIRoutes(r *gin.Engine) {
	api := r.Group("/api")
	{
		// Auth & user preferences
		auth := api.Group("/auth")
		{
			auth.POST("/login", handlers.Login)
			auth.GET("/me", middleware.AuthMiddleware(), handlers.GetUserInfo)
			auth.PUT("/preferences", middleware.AuthMiddleware(), handlers.UpdateUserPreferences)
		}

		// Family health profiles & caregiving
		profiles := api.Group("/profiles")
		profiles.Use(middleware.AuthMiddleware())
		{
			profiles.GET("", handlers.ListProfiles)
			profiles.GET("/", handlers.ListProfiles)
			profiles.POST("", handlers.CreateProfile)
			profiles.POST("/", handlers.CreateProfile)
			profiles.PUT("/:id", handlers.UpdateProfile)
			profiles.DELETE("/:id", handlers.DeleteProfile)
			profiles.POST("/:id/care-code", handlers.GenerateCareCode)
			profiles.GET("/:id/caregivers", handlers.ListProfileCaregivers)
		}

		api.POST("/care/bind", middleware.AuthMiddleware(), handlers.BindCareProfile)
		api.PUT("/care/:bindingId/remark", middleware.AuthMiddleware(), handlers.UpdateCareBindingRemark)
		api.DELETE("/care/:bindingId", middleware.AuthMiddleware(), handlers.DeleteCareBinding)

		// Records routes (require auth)
		records := api.Group("/records")
		records.Use(middleware.AuthMiddleware())
		{
			records.GET("", middleware.HistoryLimiter(), handlers.GetRecords)
			records.GET("/", middleware.HistoryLimiter(), handlers.GetRecords)
			records.GET("/:id", middleware.HistoryLimiter(), handlers.GetRecord)
			records.POST("", middleware.RecordLimiter(), middleware.Idempotency(), handlers.CreateRecord)
			records.POST("/", middleware.RecordLimiter(), middleware.Idempotency(), handlers.CreateRecord)
			records.PUT("/:id", middleware.RecordLimiter(), handlers.UpdateRecord)
			records.DELETE("/:id", middleware.RecordLimiter(), handlers.DeleteRecord)
		}

		// OCR routes (require auth)
		ocr := api.Group("/ocr")
		ocr.Use(middleware.AuthMiddleware())
		{
			ocr.POST("/recognize", middleware.RecordLimiter(), handlers.OCRRecognize)
			ocr.POST("/verify", handlers.OCRVerify)
		}

		// Share routes
		share := api.Group("/share")
		{
			share.POST("/generate-token", middleware.AuthMiddleware(), middleware.ShareGenLimiter(), handlers.GenerateShareToken)
			share.GET("/list", middleware.AuthMiddleware(), handlers.ListShareTokens)
			share.PUT("/remark/:token", middleware.AuthMiddleware(), handlers.UpdateShareTokenRemark)
			share.POST("/revoke/:token", middleware.AuthMiddleware(), handlers.RevokeShareToken)
			share.POST("/import", middleware.AuthMiddleware(), middleware.ShareViewLimiter(), handlers.ImportShareToken)
			share.GET("/preview/:token", middleware.ShareViewLimiter(), handlers.PreviewShareToken)
			share.GET("/view/:token", middleware.ShareViewLimiter(), handlers.ViewShareData)
			share.GET("/html/:token", middleware.ShareViewLimiter(), handlers.ViewShareHTML)
		}

		// Health insights
		api.GET("/insights", middleware.AuthMiddleware(), handlers.GetHealthInsights)

		// Medication management
		meds := api.Group("/medications")
		meds.Use(middleware.AuthMiddleware())
		{
			meds.GET("", handlers.ListMedications)
			meds.GET("/", handlers.ListMedications)
			meds.POST("", handlers.CreateMedication)
			meds.POST("/", handlers.CreateMedication)
			meds.PUT("/:id", handlers.UpdateMedication)
			meds.DELETE("/:id", handlers.DeleteMedication)
			meds.POST("/log", handlers.LogMedication)
			meds.DELETE("/log/:id", handlers.UndoMedicationLog)
			meds.GET("/adherence", handlers.GetMedicationAdherence)
		}

		// Reminder preferences & one-time subscribe quota
		api.GET("/reminders/prefs", middleware.AuthMiddleware(), handlers.GetReminderPrefs)
		api.PUT("/reminders/prefs", middleware.AuthMiddleware(), handlers.UpdateReminderPrefs)
		api.POST("/reminders/subscribe-grant", middleware.AuthMiddleware(), handlers.GrantSubscribeQuota)

		// Data export & account management
		api.GET("/export/json", middleware.AuthMiddleware(), handlers.ExportUserData)
		api.GET("/export/csv", middleware.AuthMiddleware(), handlers.ExportUserDataCSV)
		api.DELETE("/account", middleware.AuthMiddleware(), handlers.DeleteAccount)

		// Support tickets
		tickets := api.Group("/tickets")
		tickets.Use(middleware.AuthMiddleware())
		{
			tickets.POST("", handlers.CreateTicket)
			tickets.POST("/", handlers.CreateTicket)
			tickets.GET("", handlers.ListTickets)
			tickets.GET("/", handlers.ListTickets)
			tickets.GET("/:id/messages", handlers.GetTicketMessages)
			tickets.POST("/:id/reply", handlers.ReplyToTicket)
		}

		// Feedback routes
		api.POST("/feedback", middleware.AuthMiddleware(), handlers.PostFeedback)

		// Admin routes (require login + is_admin)
		admin := api.Group("/admin")
		admin.Use(middleware.AuthMiddleware())
		admin.Use(handlers.AdminAuthMiddleware())
		{
			admin.GET("/tickets", handlers.AdminListTickets)
			admin.POST("/tickets/:id/reply", handlers.AdminReplyTicket)
			admin.POST("/tickets/:id/close", handlers.AdminCloseTicket)
			admin.GET("/users/search", handlers.AdminSearchUsers)
			admin.GET("/analytics", handlers.AdminGetAnalytics)
		}
	}

	// Also mount share routes at root /share for cleaner HTML links
	r.GET("/share/html/:token", middleware.ShareViewLimiter(), handlers.ViewShareHTML)
	r.GET("/share/view/:token", middleware.ShareViewLimiter(), handlers.ViewShareData)
}
