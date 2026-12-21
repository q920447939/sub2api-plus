package opshub

import (
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// ParseAllowedCIDRs parses a comma-separated list of CIDR ranges or single IP addresses.
func ParseAllowedCIDRs(raw string) ([]*net.IPNet, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]*net.IPNet, 0, len(parts))
	for _, p := range parts {
		item := strings.TrimSpace(p)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			_, cidr, err := net.ParseCIDR(item)
			if err != nil {
				return nil, fmt.Errorf("invalid cidr %q: %w", item, err)
			}
			out = append(out, cidr)
			continue
		}
		ip := net.ParseIP(item)
		if ip == nil {
			return nil, fmt.Errorf("invalid ip %q", item)
		}
		bits := 128
		if v4 := ip.To4(); v4 != nil {
			ip = v4
			bits = 32
		}
		out = append(out, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	return out, nil
}

// ReadOnlyAuth enforces fail-closed Bearer token authentication and optional IP CIDR allowlisting
// for the read-only Ops Hub snapshot endpoint.
func ReadOnlyAuth(token string, allowedCIDRs []*net.IPNet) gin.HandlerFunc {
	expected := strings.TrimSpace(token)
	return func(c *gin.Context) {
		if expected == "" {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"code":    "OPSHUB_DISABLED",
				"message": "ops-hub read token not configured",
			})
			return
		}
		if len(allowedCIDRs) > 0 {
			ip := net.ParseIP(c.ClientIP())
			allowed := false
			for _, cidr := range allowedCIDRs {
				if ip != nil && cidr != nil && cidr.Contains(ip) {
					allowed = true
					break
				}
			}
			if !allowed {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
					"code":    "IP_NOT_ALLOWED",
					"message": "client ip not in ops-hub allowlist",
				})
				return
			}
		}
		authHeader := c.GetHeader("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(authHeader, prefix) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    "UNAUTHORIZED",
				"message": "bearer token required",
			})
			return
		}
		presented := strings.TrimSpace(authHeader[len(prefix):])
		if len(presented) != len(expected) || subtle.ConstantTimeCompare([]byte(presented), []byte(expected)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    "INVALID_TOKEN",
				"message": "invalid ops-hub read token",
			})
			return
		}
		c.Next()
	}
}
