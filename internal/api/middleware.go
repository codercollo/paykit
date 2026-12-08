package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/codercollo/paykit/internal/auth"
	"github.com/codercollo/paykit/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	ClaimsContextKey      = "paykit_claims"
	IdempotencyHeaderName = "Idempotency-Key"
)

type recordedResponse struct {
	gin.ResponseWriter
	body   *bytes.Buffer
	status int
}

func (r *recordedResponse) Write(b []byte) (int, error) {
	r.body.Write(b)
	return r.ResponseWriter.Write(b)
}

func (r *recordedResponse) WriteString(s string) (int, error) {
	r.body.WriteString(s)
	return r.ResponseWriter.WriteString(s)
}

func (r *recordedResponse) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func RequestLogger(logger *slog.Logger) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		start := time.Now().UTC()
		c.Next()

		latency := time.Since(start)
		status := c.Writer.Status()
		attrs := []any{
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", status,
			"latency_ms", latency.Milliseconds(),
			"client_ip", c.ClientIP(),
		}
		if len(c.Errors) > 0 {
			attrs = append(attrs, "errors", c.Errors.String())
		}

		switch {
		case status >= http.StatusInternalServerError:
			logger.Error("http request completed", attrs...)
		case status >= http.StatusBadRequest:
			logger.Warn("http request completed", attrs...)
		default:
			logger.Info("http request completed", attrs...)
		}
	}
}

func CORS(allowedOrigins []string) gin.HandlerFunc {
	allowAll := len(allowedOrigins) == 0
	allowedSet := make(map[string]struct{}, len(allowedOrigins))
	for _, o := range allowedOrigins {
		trimmed := strings.TrimSpace(o)
		if trimmed == "*" {
			allowAll = true
		}
		if trimmed != "" {
			allowedSet[trimmed] = struct{}{}
		}
	}

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if allowAll {
			c.Header("Access-Control-Allow-Origin", "*")
		} else if _, ok := allowedSet[origin]; ok {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Vary", "Origin")
		}

		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Request-ID")
		c.Header("Access-Control-Expose-Headers", "X-Idempotent-Replayed, X-RateLimit-Remaining")
		c.Header("Access-Control-Max-Age", "86400")

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

type clientBucket struct {
	tokens     float64
	lastRefill time.Time
}

func RateLimit(requestsPerSecond float64, burst int) gin.HandlerFunc {
	if requestsPerSecond <= 0 {
		requestsPerSecond = 50
	}
	if burst <= 0 {
		burst = 100
	}

	var mu sync.Mutex
	buckets := make(map[string]*clientBucket)

	return func(c *gin.Context) {
		key := c.ClientIP()
		if rawClaims, exists := c.Get(ClaimsContextKey); exists {
			if claims, ok := rawClaims.(*auth.Claims); ok && claims.Subject != "" {
				key = claims.Subject
			}
		}

		now := time.Now().UTC()
		mu.Lock()
		b, ok := buckets[key]
		if !ok {
			b = &clientBucket{
				tokens:     float64(burst),
				lastRefill: now,
			}
			buckets[key] = b
		}

		elapsed := now.Sub(b.lastRefill).Seconds()
		b.lastRefill = now
		b.tokens += elapsed * requestsPerSecond
		if b.tokens > float64(burst) {
			b.tokens = float64(burst)
		}

		if b.tokens < 1.0 {
			mu.Unlock()
			c.Header("Retry-After", "1")
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error": "rate limit exceeded",
			})
			return
		}

		b.tokens -= 1.0
		remaining := int(b.tokens)
		mu.Unlock()

		c.Header("X-RateLimit-Remaining", string(rune('0'+min(remaining, 9))))
		c.Next()
	}
}

func PASETOAuth(maker *auth.TokenMaker, requiredRole string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if maker == nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"error": "authentication is not configured",
			})
			return
		}

		authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "missing authorization header",
			})
			return
		}

		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "invalid bearer token format",
			})
			return
		}

		claims, err := maker.VerifyToken(strings.TrimSpace(parts[1]))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": err.Error(),
			})
			return
		}

		if err := auth.Authorize(claims, requiredRole); err != nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": err.Error(),
			})
			return
		}

		c.Set(ClaimsContextKey, claims)
		c.Next()
	}
}

func Idempotency(idem *service.IdempotencyService, scope string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if idem == nil {
			c.Next()
			return
		}

		key := strings.TrimSpace(c.GetHeader(IdempotencyHeaderName))
		if key == "" {
			c.Next()
			return
		}

		rawBody, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error": "failed to read request body",
			})
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewBuffer(rawBody))

		effectiveScope := scope
		if effectiveScope == "" {
			effectiveScope = c.Request.Method + ":" + c.FullPath()
		}

		captureBuf := &bytes.Buffer{}
		captureWriter := &recordedResponse{
			ResponseWriter: c.Writer,
			body:           captureBuf,
			status:         http.StatusOK,
		}
		c.Writer = captureWriter

		res, err := idem.Execute(c.Request.Context(), effectiveScope, key, rawBody, func(_ context.Context) (int32, any, error) {
			c.Next()
			if len(c.Errors) > 0 {
				return int32(captureWriter.status), nil, c.Errors.Last().Err
			}
			var parsed any
			if err := json.Unmarshal(captureBuf.Bytes(), &parsed); err != nil {
				parsed = captureBuf.String()
			}
			return int32(captureWriter.status), parsed, nil
		})

		c.Writer = captureWriter.ResponseWriter

		if err != nil {
			switch {
			case errors.Is(err, service.ErrIdempotencyMismatch):
				c.AbortWithStatusJSON(http.StatusUnprocessableEntity, gin.H{
					"error": err.Error(),
				})
			case errors.Is(err, service.ErrIdempotencyInFlight):
				c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
					"error": err.Error(),
				})
			default:
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
					"error": err.Error(),
				})
			}
			return
		}

		if res.Replayed {
			c.Header("X-Idempotent-Replayed", "true")
			code := int(res.StatusCode)
			if code <= 0 {
				code = http.StatusOK
			}
			c.Data(code, "application/json; charset=utf-8", res.ResponseBody)
			c.Abort()
		}
	}
}
