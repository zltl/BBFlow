package middleware

import (
	"bytes"
	"context"
	"net/http"

	"bbflow-server/db"

	"github.com/gin-gonic/gin"
)

type bodyCaptureWriter struct {
	gin.ResponseWriter
	body *bytes.Buffer
}

func (w *bodyCaptureWriter) Write(b []byte) (int, error) {
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

func (w *bodyCaptureWriter) WriteString(s string) (int, error) {
	w.body.WriteString(s)
	return w.ResponseWriter.WriteString(s)
}

// Idempotency checks the Idempotency-Key header for POST requests.
// If the key was seen before, returns the cached response status and body.
func Idempotency() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost {
			c.Next()
			return
		}

		key := c.GetHeader("Idempotency-Key")
		if key == "" || db.Pool == nil {
			c.Next()
			return
		}

		openid := c.GetString("openid")
		ctx := context.Background()

		// Check for existing response
		var status int
		var body string
		err := db.Pool.QueryRow(ctx,
			`SELECT response_status, COALESCE(response_body, '')
			 FROM idempotency_keys
			 WHERE key = $1 AND user_id = $2`,
			key, openid).Scan(&status, &body)
		if err == nil && status >= 200 && status < 500 {
			c.Header("X-Idempotency-Replayed", "true")
			c.Data(status, "application/json; charset=utf-8", []byte(body))
			c.Abort()
			return
		}

		// Wrap response writer to capture status and response body
		bw := &bodyCaptureWriter{
			ResponseWriter: c.Writer,
			body:           bytes.NewBuffer(nil),
		}
		c.Writer = bw

		// Process the request normally
		c.Next()

		// Cache both response status and non-null response body (best effort)
		respStatus := bw.Status()
		if respStatus >= 200 && respStatus < 500 {
			_, _ = db.Pool.Exec(ctx,
				`INSERT INTO idempotency_keys (key, user_id, response_status, response_body)
				 VALUES ($1, $2, $3, $4)
				 ON CONFLICT (key) DO NOTHING`,
				key, openid, respStatus, bw.body.String())
		}
	}
}
