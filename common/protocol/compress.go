// compress 把已建立的隧道流包装成 flate 压缩通道
//
// 只有建流指令与回告都确认支持压缩才启用，旧对端按明文转发
// 两个方向各持有独立的压缩状态，写入串行化后立即冲刷以免小数据滞留
package protocol

import (
	"compress/flate"
	"io"
	"net"
	"sync"
	"time"
)

// 压缩通道参数
const closeFlushTimeout = time.Second // 关闭时冲刷末帧的最长等待

// CompressConn 在一条 net.Conn 上按方向分别压缩与解压，两个方向各持有独立的 flate 状态
type CompressConn struct {
	net.Conn               // 底层连接
	writeMu  sync.Mutex    // 串行化压缩器写入
	writer   *flate.Writer // 压缩器
	readMu   sync.Mutex    // 同时保护解压器的创建与读取
	reader   io.ReadCloser // 首次读取时创建的解压器
}

// NewCompressConn 把连接包装成 flate 压缩通道
func NewCompressConn(conn net.Conn) net.Conn {
	// 压缩级别是常量，创建失败时退回原始连接，只损失压缩率
	writer, err := flate.NewWriter(conn, flate.BestSpeed)
	if err != nil {
		return conn
	}
	return &CompressConn{Conn: conn, writer: writer}
}

// Read 读取并解压对端写出的压缩流
func (c *CompressConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if c.reader == nil {
		c.reader = flate.NewReader(c.Conn)
	}
	return c.reader.Read(p)
}

// Write 压缩写出并立即冲刷，避免小数据滞留在压缩缓冲里拖高延迟
func (c *CompressConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.writer.Write(p); err != nil {
		return 0, err
	}
	if err := c.writer.Flush(); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Close 冲刷压缩器剩余数据后关闭底层连接
func (c *CompressConn) Close() error {
	// 先打断可能卡住的写，避免 Close 被写锁拖住
	_ = c.Conn.SetWriteDeadline(time.Now().Add(closeFlushTimeout))
	c.writeMu.Lock()
	_ = c.writer.Close()
	c.writeMu.Unlock()
	err := c.Conn.Close()
	// 连接已关闭，阻塞中的读已返回，此时再释放解压器
	c.readMu.Lock()
	if c.reader != nil {
		_ = c.reader.Close()
	}
	c.readMu.Unlock()
	return err
}
