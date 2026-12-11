// api 实现 Web 界面的接口：服务端返回匿名节点列表与实时推送，客户端读写配置并返回日志尾部
//
// 公开展示接口用独立结构体裁剪字段，避免把来源 IP 与客户端名泄露出去
// 客户端接口在设置口令时要求同一口令，页面路由都挂在 WebPath 决定的前缀下
package webui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"tunnelexit/app"
	"tunnelexit/webui/assets"
)

// handlePage 输出本角色对应的页面，服务端是展示页、客户端是配置页
func (u *UI) handlePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != u.basePath() {
		http.NotFound(w, r)
		return
	}
	template, title, script := assets.StatusPage, "TunnelExit 节点状态", assets.StatusJS
	if u.opts.Mode == ModeClient {
		template, title, script = assets.ClientPage, "TunnelExit 客户端配置", assets.ClientJS
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, renderTemplate(template, title, u.basePath(), script))
}

// handleConfig 读取或保存客户端配置文件
func (u *UI) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, app.LoadClientConfig(u.configPath()))
	case http.MethodPost:
		u.saveConfig(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "只支持 GET 与 POST", http.StatusMethodNotAllowed)
	}
}

// configPayload 是配置页允许修改的字段集合，指针字段用于区分未提交与零值
type configPayload struct {
	ServerHost *string `json:"serverHost"` // 隧道服务端地址
	Port       *int    `json:"port"`       // 隧道服务端端口
	ServerKey  *string `json:"serverKey"`  // 服务端公钥 PEM 文本，未填写时客户端拒绝连接
	ID         *string `json:"id"`         // 客户端唯一标识
	Name       *string `json:"name"`       // 客户端显示名
	PoolSize   *int    `json:"poolSize"`   // 客户端维持的空闲连接数
}

// saveConfig 以磁盘现有配置为底叠加请求体后原子写入，未提供的字段保持原值
func (u *UI) saveConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxConfigBody))
	if err != nil {
		http.Error(w, "读取请求失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	path := u.configPath()
	cfg := app.DefaultClientConfig()
	if _, err := app.ReadJSON(path, &cfg); err != nil {
		app.Logf("webui", "现有配置无法解析，按默认值重新写入: %v", err)
	}
	var payload configPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		http.Error(w, "配置格式错误: "+err.Error(), http.StatusBadRequest)
		return
	}
	// 只覆盖请求里确实出现的字段
	if payload.ServerHost != nil {
		cfg.ServerHost = *payload.ServerHost
	}
	if payload.Port != nil {
		cfg.Port = *payload.Port
	}
	if payload.ServerKey != nil {
		cfg.ServerKey = *payload.ServerKey
	}
	if payload.ID != nil {
		// 客户端 ID 决定 SOCKS5 端口，非法取值直接拒绝
		id := strings.TrimSpace(*payload.ID)
		if !app.ValidClientID(id) {
			http.Error(w, "客户端 ID 只能由字母、数字、连字符与下划线组成，长度 1-64", http.StatusBadRequest)
			return
		}
		cfg.ID = id
	}
	if payload.Name != nil {
		cfg.Name = strings.TrimSpace(*payload.Name)
	}
	if payload.PoolSize != nil {
		cfg.PoolSize = *payload.PoolSize
	}
	if err := app.SaveClientConfig(path, cfg); err != nil {
		http.Error(w, "保存配置失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	app.Logf("webui", "配置已通过界面更新: %s", path)
	u.applySaved()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "配置已保存并立即生效",
	})
}

// applySaved 把保存结果交给入口回调，由入口按新参数重建隧道连接
func (u *UI) applySaved() {
	if u.opts.OnConfigSaved == nil {
		return
	}
	u.opts.OnConfigSaved()
}

// nodeView 是公开展示接口返回的匿名节点数据，不复用 app.NodeStatus 以强制匿名化
type nodeView struct {
	Port          int           `json:"port"`          // 分配给该节点的 SOCKS5 端口
	Region        string        `json:"region"`        // 来源 IP 的归属地展示文本
	Place         string        `json:"place"`         // 地图落点键，空串表示无法定位
	State         app.NodeState `json:"state"`         // 当前状态
	Up            uint64        `json:"up"`            // 累计上行字节数
	Down          uint64        `json:"down"`          // 累计下行字节数
	UpSpeed       int64         `json:"upSpeed"`       // 最近采样区间的上行速率，单位字节每秒
	DownSpeed     int64         `json:"downSpeed"`     // 最近采样区间的下行速率，单位字节每秒
	ActiveStreams int           `json:"activeStreams"` // 当前正在转发的流数量
	TotalStreams  uint64        `json:"totalStreams"`  // 累计建立过的流数量
	LastSeen      time.Time     `json:"lastSeen"`      // 最近一次确认在线的时间，零值表示从未在线
}

// nodeViews 把节点状态裁剪成公开字段，速率由调用方按需填充
func nodeViews(nodes []app.NodeStatus) []nodeView {
	views := make([]nodeView, 0, len(nodes))
	for _, node := range nodes {
		views = append(views, nodeView{
			Port:          node.Port,
			Region:        node.Region,
			Place:         node.Place,
			State:         node.State,
			Up:            node.Up,
			Down:          node.Down,
			ActiveStreams: node.ActiveStreams,
			TotalStreams:  node.TotalStreams,
			LastSeen:      node.LastSeen,
		})
	}
	return views
}

// handleNodes 返回匿名节点列表，内容未变时返回未修改状态
func (u *UI) handleNodes(w http.ResponseWriter, r *http.Request) {
	payload, err := json.Marshal(nodeViews(u.nodes()))
	if err != nil {
		http.Error(w, "节点数据编码失败", http.StatusInternalServerError)
		return
	}
	tag := etagOf(payload)
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	// 允许缓存，但每次都回源确认内容是否变化
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

// etagOf 用负载摘要生成 ETag，内容不变时同一个值
func etagOf(payload []byte) string {
	sum := sha256.Sum256(payload)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

// nodeFeed 是实时推送的一帧数据，首帧全量，之后只给变化的节点与已消失的端口
type nodeFeed struct {
	Reset   bool       `json:"reset,omitempty"`   // 本次为全量快照
	Nodes   []nodeView `json:"nodes"`             // 节点列表
	Removed []int      `json:"removed,omitempty"` // 已消失的节点端口
}

// handleStream 用 SSE 持续推送节点列表，首帧全量、之后只推增量
func (u *UI) handleStream(w http.ResponseWriter, r *http.Request) {
	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Time{}); err != nil {
		http.Error(w, "当前连接不支持实时推送", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	sampler := &speedSampler{}
	// sent 是已推送的节点，nil 表示还没推过全量
	var sent map[int]nodeView
	for {
		views := nodeViews(u.nodes())
		sampler.measure(views, time.Now())
		feed := buildFeed(sent, views)
		payload, err := json.Marshal(feed)
		if err != nil {
			return
		}
		// 客户端不再读取时靠写截止时间回收协程
		if err := controller.SetWriteDeadline(time.Now().Add(streamWriteTimeout)); err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
			return
		}
		if err := controller.Flush(); err != nil {
			return
		}
		sent = indexViews(views)
		select {
		case <-r.Context().Done():
			return
		case <-time.After(streamInterval):
		}
	}
}

// indexViews 按端口给节点建索引，作为下一轮增量的比较基准
func indexViews(views []nodeView) map[int]nodeView {
	index := make(map[int]nodeView, len(views))
	for _, view := range views {
		index[view.Port] = view
	}
	return index
}

// buildFeed 组装推送帧，没有基准时给全量快照，否则只给增量
func buildFeed(sent map[int]nodeView, views []nodeView) nodeFeed {
	if sent == nil {
		return nodeFeed{Reset: true, Nodes: views}
	}
	changed := make([]nodeView, 0, len(views))
	present := make(map[int]struct{}, len(views))
	for _, view := range views {
		present[view.Port] = struct{}{}
		if previous, ok := sent[view.Port]; !ok || previous != view {
			changed = append(changed, view)
		}
	}
	removed := make([]int, 0, len(sent))
	for port := range sent {
		if _, ok := present[port]; !ok {
			removed = append(removed, port)
		}
	}
	sort.Ints(removed)
	return nodeFeed{Nodes: changed, Removed: removed}
}

// speedSampler 按节点端口保存上一轮的累计字节与时刻，用于换算即时速率
type speedSampler struct {
	last map[int]speedSample
}

// speedSample 是某个节点一轮采样的累计字节数与时刻
type speedSample struct {
	up   uint64
	down uint64
	at   time.Time
}

// measure 按与上一轮的间隔填充速率字段并记录本轮采样，已消失的端口随之淘汰
func (s *speedSampler) measure(views []nodeView, now time.Time) {
	seen := make(map[int]speedSample, len(views))
	for i := range views {
		view := &views[i]
		if previous, ok := s.last[view.Port]; ok {
			seconds := now.Sub(previous.at).Seconds()
			view.UpSpeed = rate(view.Up, previous.up, seconds)
			view.DownSpeed = rate(view.Down, previous.down, seconds)
		}
		seen[view.Port] = speedSample{up: view.Up, down: view.Down, at: now}
	}
	s.last = seen
}

// rate 用两轮累计字节差除以间隔得到每秒字节数，计数回退时记为零
func rate(current uint64, previous uint64, seconds float64) int64 {
	if current <= previous || seconds <= 0 {
		return 0
	}
	return int64(float64(current-previous) / seconds)
}

// handleLog 返回程序日志的末尾若干行，仅客户端界面使用
func (u *UI) handleLog(w http.ResponseWriter, r *http.Request) {
	count := defaultLogLines
	if value := r.URL.Query().Get("lines"); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 && parsed <= maxLogLines {
			count = parsed
		}
	}
	path := app.LogPath(u.opts.AppDir)
	lines, err := tailLines(path, count)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"lines": []string{}, "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
}

// tailLines 读取文件末尾的若干行，文件不存在时返回空列表
func tailLines(path string, count int) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	// 只从尾部倒着读够用的块，不把整份日志读进内存
	const chunkSize = 64 * 1024
	offset := info.Size()
	var data []byte
	for offset > 0 {
		step := int64(chunkSize)
		if step > offset {
			step = offset
		}
		offset -= step
		buffer := make([]byte, step)
		if _, err := file.ReadAt(buffer, offset); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		data = append(buffer, data...)
		if bytes.Count(data, []byte("\n")) > count {
			break
		}
	}
	text := strings.TrimRight(string(data), "\r\n")
	if text == "" {
		return []string{}, nil
	}
	lines := strings.Split(text, "\n")
	// 回读到中间时首行被截断，去掉它
	if offset > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	return lines, nil
}

// writeJSON 输出 JSON 响应
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
