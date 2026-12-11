// mux 在单条数据连接上按流标识复用多条隧道流，未协商复用时会话整体回退独立连接模式
package protocol

import (
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// 复用通道上的错误
var (
	// ErrSessionClosed 表示载体已经结束，新流不再接受登记
	ErrSessionClosed = errors.New("复用连接已关闭")
	// ErrStreamExists 表示流标识已被占用
	ErrStreamExists = errors.New("流标识已登记")
	// ErrReplyNotRegistered 表示等待建流回告前没有先登记等待通道
	ErrReplyNotRegistered = errors.New("建流回告的等待通道未登记")
)

// MuxSession 在一条数据连接上按流标识复用多条隧道流
type MuxSession struct {
	conn      net.Conn                            // 承载复用的连接
	writeMu   sync.Mutex                          // 串行化连接上的帧写入
	mu        sync.Mutex                          // 保护 streams 与 pending
	streams   map[uint64]*MuxStream               // 已登记的隧道流
	pending   map[uint64]chan NewWorkConn         // 等待建流回告的通道
	onStream  func(*MuxSession, NewStreamRequest) // 收到建流指令时的回调
	closed    chan struct{}                       // 会话结束时关闭
	closeOnce sync.Once                           // 保证结束流程只执行一次
}

// NewMuxSession 在已协商复用的连接上创建会话，onStream 为 nil 表示不承接建流指令
func NewMuxSession(conn net.Conn, onStream func(*MuxSession, NewStreamRequest)) *MuxSession {
	return &MuxSession{
		conn:     conn,
		streams:  make(map[uint64]*MuxStream),
		pending:  make(map[uint64]chan NewWorkConn),
		onStream: onStream,
		closed:   make(chan struct{}),
	}
}

// Serve 读取连接上的帧并分发，连接结束或被关闭时返回，返回前关闭连接与全部流
func (s *MuxSession) Serve() {
	// 坏帧早退时连接同样要关闭
	defer s.conn.Close()
	defer s.closeAll()
	for {
		frame, err := ReadFrame(s.conn)
		if err != nil {
			return
		}
		switch frame.Type {
		case FrameHeartbeat:
			// 保活帧只用于维持链路
		case FrameNewStream:
			var request NewStreamRequest
			if err := DecodeJSON(frame.Payload, &request); err != nil {
				return
			}
			if s.onStream != nil {
				go s.onStream(s, request)
			}
		case FrameNewWorkConn:
			var message NewWorkConn
			if err := DecodeJSON(frame.Payload, &message); err != nil {
				return
			}
			s.deliverReply(message)
		case FrameData:
			s.deliverData(frame)
		case FrameStreamClose:
			s.closeByPeer(frame.StreamID)
		default:
			// 未知帧类型直接结束会话
			return
		}
	}
}

// WriteFrame 在连接上串行写出一帧
func (s *MuxSession) WriteFrame(frame Frame) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return WriteFrame(s.conn, frame)
}

// Open 登记一条流并返回其读写端，会话已结束或流标识重复时返回 nil
func (s *MuxSession) Open(streamID uint64) *MuxStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isClosedLocked() || s.streams[streamID] != nil {
		return nil
	}
	stream := newMuxStream(s, streamID)
	s.streams[streamID] = stream
	return stream
}

// OpenAwait 登记一条流并登记它的建流回告等待通道，必须在写出建流指令之前调用
func (s *MuxSession) OpenAwait(streamID uint64) (*MuxStream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isClosedLocked() {
		return nil, ErrSessionClosed
	}
	if _, exists := s.streams[streamID]; exists {
		return nil, ErrStreamExists
	}
	stream := newMuxStream(s, streamID)
	s.streams[streamID] = stream
	s.pending[streamID] = make(chan NewWorkConn, 1)
	return stream, nil
}

// newMuxStream 构造一条流的读写端
func newMuxStream(session *MuxSession, streamID uint64) *MuxStream {
	reader, writer := io.Pipe()
	return &MuxStream{session: session, id: streamID, reader: reader, writer: writer}
}

// isClosedLocked 在已持有锁时判断会话是否已结束
func (s *MuxSession) isClosedLocked() bool {
	select {
	case <-s.closed:
		return true
	default:
		return false
	}
}

// WaitReply 等待指定流的建流回告，等待通道由 OpenAwait 预先登记
func (s *MuxSession) WaitReply(streamID uint64, timeout time.Duration) (NewWorkConn, error) {
	s.mu.Lock()
	waiter, ok := s.pending[streamID]
	s.mu.Unlock()
	if !ok {
		return NewWorkConn{}, ErrReplyNotRegistered
	}
	defer func() {
		s.mu.Lock()
		delete(s.pending, streamID)
		s.mu.Unlock()
	}()
	select {
	case message := <-waiter:
		return message, nil
	case <-time.After(timeout):
		return NewWorkConn{}, errors.New("等待建流回告超时")
	case <-s.closed:
		return NewWorkConn{}, ErrSessionClosed
	}
}

// Discard 撤销一条尚未交付的流登记，并通知对端关闭该流
func (s *MuxSession) Discard(streamID uint64) {
	s.mu.Lock()
	stream := s.streams[streamID]
	delete(s.streams, streamID)
	delete(s.pending, streamID)
	s.mu.Unlock()
	if stream != nil {
		stream.discard()
	}
	_ = s.WriteFrame(Frame{Type: FrameStreamClose, StreamID: streamID})
}

// Close 关闭底层连接并结束全部流，Serve 随之返回
func (s *MuxSession) Close() error {
	// Serve 可能正卡在写流内管道上，结束全部流让卡住的写立刻报错
	err := s.conn.Close()
	s.closeAll()
	return err
}

// deliverReply 把建流回告交给等待方，没有等待方时忽略
func (s *MuxSession) deliverReply(message NewWorkConn) {
	s.mu.Lock()
	waiter, ok := s.pending[message.StreamID]
	delete(s.pending, message.StreamID)
	s.mu.Unlock()
	if ok {
		waiter <- message
	}
}

// deliverData 把数据帧写入对应流，流已不存在时回告关闭让对端尽快失败
func (s *MuxSession) deliverData(frame Frame) {
	s.mu.Lock()
	stream := s.streams[frame.StreamID]
	s.mu.Unlock()
	if stream == nil {
		_ = s.WriteFrame(Frame{Type: FrameStreamClose, StreamID: frame.StreamID})
		return
	}
	// 写入流内管道即完成背压传递
	_, _ = stream.write(frame.Payload)
}

// closeByPeer 处理对端的流关闭，读方向得到 EOF，写方向报错
func (s *MuxSession) closeByPeer(streamID uint64) {
	s.mu.Lock()
	stream := s.streams[streamID]
	delete(s.streams, streamID)
	s.mu.Unlock()
	if stream != nil {
		stream.peerClosed()
	}
}

// removeStream 撤销流登记
func (s *MuxSession) removeStream(streamID uint64) {
	s.mu.Lock()
	delete(s.streams, streamID)
	s.mu.Unlock()
}

// closeAll 结束会话并让所有流的读写端解除阻塞
func (s *MuxSession) closeAll() {
	s.closeOnce.Do(func() {
		close(s.closed)
	})
	s.mu.Lock()
	streams := s.streams
	s.streams = make(map[uint64]*MuxStream)
	s.mu.Unlock()
	for _, stream := range streams {
		stream.peerClosed()
	}
}

// MuxStream 是复用连接上的一条隧道流，读写行为等价于独立连接
type MuxStream struct {
	session   *MuxSession    // 所属复用会话
	id        uint64         // 流标识
	reader    *io.PipeReader // 读端，接收对端写来的数据
	writer    *io.PipeWriter // 写端，存放待读走的数据
	closed    atomic.Bool    // 流已结束，写方向直接报错
	closeOnce sync.Once      // 保证结束流程只执行一次
}

// Read 读取对端写来的流数据
func (m *MuxStream) Read(p []byte) (int, error) {
	return m.reader.Read(p)
}

// Write 把数据按帧负载上限分块写出，流已结束时立即报错
func (m *MuxStream) Write(p []byte) (int, error) {
	if m.closed.Load() {
		return 0, net.ErrClosed
	}
	for written := 0; written < len(p); {
		size := len(p) - written
		if size > MaxDataPayload {
			size = MaxDataPayload
		}
		if err := m.session.WriteFrame(Frame{Type: FrameData, StreamID: m.id, Payload: p[written : written+size]}); err != nil {
			return written, err
		}
		written += size
	}
	return len(p), nil
}

// Close 关闭流并通知对端
func (m *MuxStream) Close() error {
	m.closeOnce.Do(func() {
		m.closed.Store(true)
		m.session.removeStream(m.id)
		_ = m.reader.Close()
		_ = m.writer.Close()
		_ = m.session.WriteFrame(Frame{Type: FrameStreamClose, StreamID: m.id})
	})
	return nil
}

// write 供分发协程写入对端数据
func (m *MuxStream) write(p []byte) (int, error) {
	return m.writer.Write(p)
}

// peerClosed 处理对端关闭，读方向返回 io.ErrClosedPipe，写方向报错
func (m *MuxStream) peerClosed() {
	m.closeOnce.Do(func() {
		m.closed.Store(true)
		_ = m.writer.CloseWithError(nil)
		_ = m.reader.Close()
	})
}

// discard 撤销登记后静默关闭两端，关闭帧由 Discard 单独发送
func (m *MuxStream) discard() {
	m.closeOnce.Do(func() {
		m.closed.Store(true)
		_ = m.reader.Close()
		_ = m.writer.Close()
	})
}
