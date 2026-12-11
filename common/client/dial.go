// dial 负责客户端本地出网拨号，并把失败原因归类上报给服务端
//
// 归类结果由服务端映射成 SOCKS5 应答码，外部客户端据此看到端口拒绝、不可达等具体原因
package client

import (
	"errors"
	"net"
	"strconv"
	"syscall"
	"time"

	"tunnelexit/protocol"
)

// dialTarget 在本地建立到目标地址的连接
func dialTarget(host string, port int, timeout time.Duration) (net.Conn, string, error) {
	// 返回的 reason 用于让服务端选择对应的 SOCKS5 应答码
	address := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", address, timeout)
	if err != nil {
		return nil, classifyDialError(err), err
	}
	return conn, "", nil
}

// classifyDialError 把拨号错误归类为协议约定的失败原因
func classifyDialError(err error) string {
	if err == nil {
		return ""
	}
	// 域名解析失败归为地址不可达，解析超时单独归为超时
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsTimeout {
			return protocol.ReasonTimeout
		}
		return protocol.ReasonUnreachable
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return protocol.ReasonRefused
	}
	if errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return protocol.ReasonUnreachable
	}
	if errors.Is(err, syscall.ETIMEDOUT) {
		return protocol.ReasonTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return protocol.ReasonTimeout
	}
	return protocol.ReasonOther
}
