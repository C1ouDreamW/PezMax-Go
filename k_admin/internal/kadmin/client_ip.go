package kadmin

import (
	"net"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
)

const trustedProxiesEnv = "KADMIN_TRUSTED_PROXIES"

// clientIPResolver implements an explicit trust boundary for forwarding
// headers. By default no proxy is trusted, so X-Forwarded-For / X-Real-IP are
// ignored and the TCP peer address is authoritative. Only when RemoteAddr
// matches a configured CIDR do we read the IP injected by the edge proxy.
type clientIPResolver struct {
	trusted []*net.IPNet
}

func newClientIPResolverFromEnv() *clientIPResolver {
	return newClientIPResolver(os.Getenv(trustedProxiesEnv))
}

func newClientIPResolver(raw string) *clientIPResolver {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	resolver := &clientIPResolver{}
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		if strings.Contains(field, "/") {
			_, network, err := net.ParseCIDR(field)
			if err == nil {
				resolver.trusted = append(resolver.trusted, network)
			}
			continue
		}
		ip := net.ParseIP(field)
		if ip == nil {
			continue
		}
		bits := 128
		if ip4 := ip.To4(); ip4 != nil {
			ip = ip4
			bits = 32
		}
		resolver.trusted = append(resolver.trusted, &net.IPNet{
			IP:   ip,
			Mask: net.CIDRMask(bits, bits),
		})
	}
	return resolver
}

func (r *clientIPResolver) resolve(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	remote := requestRemoteIP(c.Request.RemoteAddr)
	if remote == nil {
		return strings.TrimSpace(c.Request.RemoteAddr)
	}
	if r == nil || !r.trustedIP(remote) {
		return remote.String()
	}

	if forwarded := c.GetHeader("X-Forwarded-For"); strings.TrimSpace(forwarded) != "" {
		if ip := r.resolveForwardedFor(forwarded); ip != nil {
			return ip.String()
		}
	}
	if realIP := parseClientIPHeader(c.GetHeader("X-Real-IP")); realIP != nil {
		return realIP.String()
	}
	return remote.String()
}

func (r *clientIPResolver) resolveForwardedFor(value string) net.IP {
	parts := strings.Split(value, ",")
	ips := make([]net.IP, 0, len(parts))
	for _, part := range parts {
		ip := parseClientIPHeader(part)
		if ip == nil {
			// Malformed forwarding chain: fail closed to the peer address
			// (caller may still try X-Real-IP / RemoteAddr) rather than trust it.
			return nil
		}
		ips = append(ips, ip)
	}
	if len(ips) == 0 {
		return nil
	}
	// Walk right-to-left, skipping hops that are themselves trusted proxies.
	// This never picks a client-supplied leftmost value when a real hop exists.
	for index := len(ips) - 1; index >= 0; index-- {
		if !r.trustedIP(ips[index]) {
			return ips[index]
		}
	}
	return ips[0]
}

func (r *clientIPResolver) trustedIP(ip net.IP) bool {
	if r == nil || ip == nil {
		return false
	}
	for _, network := range r.trusted {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func requestRemoteIP(remoteAddr string) net.IP {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return nil
	}
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return parseClientIPHeader(host)
	}
	return parseClientIPHeader(remoteAddr)
}

func parseClientIPHeader(value string) net.IP {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		value = strings.TrimSuffix(strings.TrimPrefix(value, "["), "]")
	}
	host := value
	if parsedHost, _, err := net.SplitHostPort(value); err == nil {
		host = parsedHost
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return nil
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ip4
	}
	return ip
}

func resolveClientIP(c *gin.Context, resolver *clientIPResolver) string {
	if resolver == nil {
		return (&clientIPResolver{}).resolve(c)
	}
	return resolver.resolve(c)
}
