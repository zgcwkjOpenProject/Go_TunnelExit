// socks5 实现 SOCKS5 CONNECT 服务，可选要求用户名密码认证
//
// 只做握手与应答码映射，实际出网交给调用方注入的拨号函数，因此同一套实现能对接隧道流
// 独立端口按无认证方式协商，共享入口按账号密码决定由哪个客户端出网
package socks5

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

// SOCKS5 协议取值，含义见 RFC 1928 与 RFC 1929
const (
	version5 = 0x05 // 协议版本，方法协商、请求与应答的首字节

	// 方法协商中列出的认证方式
	methodNoAuth           = 0x00 // 无认证
	methodUsernamePassword = 0x02 // 用户名密码认证
	methodNoAcceptable     = 0xFF // 没有双方都支持的方式

	// 用户名密码子协商的版本号与状态字节
	authVersion   = 0x01 // 子协商版本号
	authSucceeded = 0x00 // 子协商通过
	authRejected  = 0x01 // 子协商失败

	commandConnect = 0x01 // 请求命令，只支持 CONNECT

	// 请求中目标地址的地址类型
	addressIPv4   = 0x01 // IPv4 地址
	addressDomain = 0x03 // 域名
	addressIPv6   = 0x04 // IPv6 地址
)

// HandshakeTimeout 是握手阶段允许的最长耗时，防止半开连接占用端口
const HandshakeTimeout = 30 * time.Second

// 应答码，CONNECT 应答里的状态字节，用来说明成功或失败原因
const (
	ReplySucceeded           = 0x00 // 成功
	ReplyGeneralFailure      = 0x01 // 常规失败
	ReplyNotAllowed          = 0x02 // 规则不允许
	ReplyNetworkUnreachable  = 0x03 // 网络不可达
	ReplyHostUnreachable     = 0x04 // 目标主机不可达
	ReplyConnectionRefused   = 0x05 // 连接被拒绝
	ReplyTTLExpired          = 0x06 // 生存时间过期
	ReplyCommandNotSupported = 0x07 // 命令不受支持
	ReplyAddressNotSupported = 0x08 // 地址类型不受支持
)

// 协议层错误
var (
	// ErrNoAcceptableMethod 表示双方没有共同的认证方式
	ErrNoAcceptableMethod = errors.New("客户端未提供可接受的认证方式")
	// ErrAuthFailed 表示共享入口的用户名或密码不正确
	ErrAuthFailed = errors.New("SOCKS5 用户名或密码不正确")
	// ErrUnsupportedAuthVersion 表示认证子协商的版本不是 1
	ErrUnsupportedAuthVersion = errors.New("认证子协商的版本不受支持")
	// ErrUnsupportedCommand 表示客户端请求了 CONNECT 以外的命令
	ErrUnsupportedCommand = errors.New("仅支持 CONNECT 命令")
	// ErrUnsupportedAddress 表示客户端使用了未支持的地址类型
	ErrUnsupportedAddress = errors.New("不支持的地址类型")
)

// Stream 是隧道建立后的出网连接，读写行为等价于一条 TCP 连接
type Stream interface {
	io.ReadWriteCloser
}

// DialFunc 按目标地址建立隧道流，失败时返回错误
type DialFunc func(host string, port int) (Stream, error)

// AuthFunc 校验共享入口提交的用户名与密码，返回 false 表示认证失败
type AuthFunc func(user string, password string) bool

// AuthDialFunc 按已认证的用户名与目标地址建立隧道流
type AuthDialFunc func(user string, host string, port int) (Stream, error)

// ReplyError 把拨号失败原因映射为 SOCKS5 应答码
type ReplyError struct {
	// Reply 是返回给客户端的应答码
	Reply byte
	// Err 是原始错误，用于服务端日志
	Err error
}

// Error 返回原始错误描述
func (e *ReplyError) Error() string {
	if e.Err == nil {
		return "socks5 应答失败"
	}
	return e.Err.Error()
}

// Unwrap 暴露原始错误，便于 errors.Is 判断
func (e *ReplyError) Unwrap() error {
	return e.Err
}

// ReplyForError 把任意拨号错误转换成 SOCKS5 应答码，默认为常规失败
func ReplyForError(err error) byte {
	var replyErr *ReplyError
	if errors.As(err, &replyErr) && replyErr.Reply != 0 {
		return replyErr.Reply
	}
	return ReplyGeneralFailure
}

// Handle 处理一条无认证的 SOCKS5 连接，完成握手、拨号并双向转发数据
func Handle(conn net.Conn, dial DialFunc) error {
	return serve(conn, nil, func(_ string, host string, port int) (Stream, error) {
		return dial(host, port)
	})
}

// HandleAuth 处理一条要求用户名密码认证的 SOCKS5 连接，认证通过后按用户名拨号
func HandleAuth(conn net.Conn, auth AuthFunc, dial AuthDialFunc) error {
	if auth == nil {
		return Handle(conn, func(host string, port int) (Stream, error) {
			return dial("", host, port)
		})
	}
	return serve(conn, auth, dial)
}

// serve 完成握手、拨号与双向转发，auth 为空表示不要求认证
func serve(conn net.Conn, auth AuthFunc, dial AuthDialFunc) error {
	// 返回的错误仅用于服务端日志，调用方应在连接结束后关闭 conn
	deadline := time.Now().Add(HandshakeTimeout)
	_ = conn.SetDeadline(deadline)
	user, err := handshake(conn, auth)
	if err != nil {
		return err
	}
	target, err := readRequest(conn)
	if err != nil {
		return err
	}
	stream, err := dial(user, target.host, target.port)
	if err != nil {
		replyErr := ReplyForError(err)
		_ = writeReply(conn, replyErr)
		return err
	}
	// 握手结束后取消超时，转发阶段由两端各自的读写错误结束
	_ = conn.SetDeadline(time.Time{})
	if err := writeReply(conn, ReplySucceeded); err != nil {
		_ = stream.Close()
		return err
	}
	relay(conn, stream)
	return nil
}

// target 是 SOCKS5 请求解析出的目标地址
type target struct {
	host string // 目标主机，可能是域名或地址字面量
	port int    // 目标端口
}

// handshake 完成方法协商，要求认证时再完成用户名密码子协商，返回认证通过的用户名
func handshake(conn net.Conn, auth AuthFunc) (string, error) {
	if err := negotiateMethod(conn, auth != nil); err != nil {
		return "", err
	}
	if auth == nil {
		return "", nil
	}
	return authenticate(conn, auth)
}

// negotiateMethod 选出双方都支持的方法，要求认证时只接受用户名密码方式
func negotiateMethod(conn net.Conn, requireAuth bool) error {
	header := make([]byte, 2)
	if _, err := io.ReadFull(conn, header); err != nil {
		return fmt.Errorf("读取方法协商头失败: %w", err)
	}
	if header[0] != version5 {
		return fmt.Errorf("不支持的 SOCKS 版本: %d", header[0])
	}
	count := int(header[1])
	if count == 0 {
		_ = writeAll(conn, []byte{version5, methodNoAcceptable})
		return ErrNoAcceptableMethod
	}
	methods := make([]byte, count)
	if _, err := io.ReadFull(conn, methods); err != nil {
		return fmt.Errorf("读取方法列表失败: %w", err)
	}
	wanted := byte(methodNoAuth)
	if requireAuth {
		wanted = methodUsernamePassword
	}
	for _, method := range methods {
		if method == wanted {
			return writeAll(conn, []byte{version5, wanted})
		}
	}
	_ = writeAll(conn, []byte{version5, methodNoAcceptable})
	return ErrNoAcceptableMethod
}

// authenticate 完成用户名密码子协商，认证失败时回告失败状态
func authenticate(conn net.Conn, auth AuthFunc) (string, error) {
	version := make([]byte, 1)
	if _, err := io.ReadFull(conn, version); err != nil {
		return "", fmt.Errorf("读取认证子协商版本失败: %w", err)
	}
	// 版本不符时无法确定后续报文长度，只能断开
	if version[0] != authVersion {
		return "", ErrUnsupportedAuthVersion
	}
	user, err := readLengthPrefixed(conn)
	if err != nil {
		return "", fmt.Errorf("读取出网账号失败: %w", err)
	}
	password, err := readLengthPrefixed(conn)
	if err != nil {
		return "", fmt.Errorf("读取出网密码失败: %w", err)
	}
	if !auth(user, password) {
		_ = writeAll(conn, []byte{authVersion, authRejected})
		return "", ErrAuthFailed
	}
	if err := writeAll(conn, []byte{authVersion, authSucceeded}); err != nil {
		return "", err
	}
	return user, nil
}

// readLengthPrefixed 读取一个长度字节与其后紧跟的内容
func readLengthPrefixed(conn net.Conn) (string, error) {
	length := make([]byte, 1)
	if _, err := io.ReadFull(conn, length); err != nil {
		return "", err
	}
	if length[0] == 0 {
		return "", nil
	}
	buffer := make([]byte, int(length[0]))
	if _, err := io.ReadFull(conn, buffer); err != nil {
		return "", err
	}
	return string(buffer), nil
}

// readRequest 解析 CONNECT 请求，仅支持 CONNECT 命令
func readRequest(conn net.Conn) (target, error) {
	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return target{}, fmt.Errorf("读取请求头失败: %w", err)
	}
	if header[0] != version5 {
		return target{}, fmt.Errorf("不支持的 SOCKS 版本: %d", header[0])
	}
	if header[1] != commandConnect {
		_ = writeReply(conn, ReplyCommandNotSupported)
		return target{}, ErrUnsupportedCommand
	}
	host, err := readAddress(conn, header[3])
	if err != nil {
		_ = writeReply(conn, ReplyAddressNotSupported)
		return target{}, err
	}
	portBytes := make([]byte, 2)
	if _, err := io.ReadFull(conn, portBytes); err != nil {
		return target{}, fmt.Errorf("读取目标端口失败: %w", err)
	}
	return target{host: host, port: int(binary.BigEndian.Uint16(portBytes))}, nil
}

// readAddress 按地址类型读取目标地址
func readAddress(conn net.Conn, addressType byte) (string, error) {
	switch addressType {
	case addressIPv4:
		buffer := make([]byte, net.IPv4len)
		if _, err := io.ReadFull(conn, buffer); err != nil {
			return "", fmt.Errorf("读取 IPv4 地址失败: %w", err)
		}
		return net.IP(buffer).String(), nil
	case addressIPv6:
		buffer := make([]byte, net.IPv6len)
		if _, err := io.ReadFull(conn, buffer); err != nil {
			return "", fmt.Errorf("读取 IPv6 地址失败: %w", err)
		}
		return net.IP(buffer).String(), nil
	case addressDomain:
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return "", fmt.Errorf("读取域名长度失败: %w", err)
		}
		if length[0] == 0 {
			return "", errors.New("域名为空")
		}
		buffer := make([]byte, int(length[0]))
		if _, err := io.ReadFull(conn, buffer); err != nil {
			return "", fmt.Errorf("读取域名失败: %w", err)
		}
		return string(buffer), nil
	default:
		return "", fmt.Errorf("%w: %d", ErrUnsupportedAddress, addressType)
	}
}

// writeReply 返回应答，绑定地址统一填 0.0.0.0:0 表示由隧道侧确定
func writeReply(conn net.Conn, reply byte) error {
	return writeAll(conn, []byte{version5, reply, 0x00, addressIPv4, 0, 0, 0, 0, 0, 0})
}

// writeAll 写完整段数据，短写时继续补齐
func writeAll(conn net.Conn, data []byte) error {
	for len(data) > 0 {
		written, err := conn.Write(data)
		if err != nil {
			return err
		}
		if written <= 0 {
			return io.ErrShortWrite
		}
		data = data[written:]
	}
	return nil
}

// relay 在两个连接之间双向转发数据，任一方向结束后同时关闭两侧
func relay(left net.Conn, right Stream) {
	done := make(chan struct{}, 2)
	copyStream := func(dst io.Writer, src io.Reader) {
		_, _ = io.Copy(dst, src)
		done <- struct{}{}
	}
	go copyStream(left, right)
	go copyStream(right, left)
	<-done
	_ = left.Close()
	_ = right.Close()
	// 等待另一方向退出，避免协程在连接释放后继续写入
	<-done
}

// FormatAddress 把主机和端口拼成 host:port 形式
func FormatAddress(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}
