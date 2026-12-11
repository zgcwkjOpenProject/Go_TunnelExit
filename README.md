# TunnelExit

服务端部署在公网服务器或 NAS 上，对外提供 SOCKS5 端口：程序把代理指向服务器的端口就能联网，真正的拨号由客户端在内网那台机器上完成，所以外面看到的是客户端所在网络的 IP，适合让公网服务器借用内网出口、让 NAS 借用本地网络出口

服务端只需公网可达并放行隧道端口与 SOCKS5 端口，客户端无需公网 IP 或端口映射；外部程序只填服务器地址与 SOCKS5 端口，不知道客户端的存在

## 快速开始

```bash
./tunnelexit-server   # 公网服务器：监听隧道端口，并对外提供 SOCKS5 端口
./tunnelexit-client   # 内网机器：主动连出，用本机网络出网
```

1. 服务端首次运行生成 `server.json` 与 `keys/`（`private_key.pem`、`server.crt`、`public_key.pem`），`keys/` 要随升级保留
2. 客户端把 `serverHost` 指向服务器、`serverKey` 填成 `keys/public_key.pem` 的整份内容，首次运行生成并保存客户端 ID
3. 服务端日志给出该客户端的 SOCKS5 端口，程序把代理指向 `服务器地址:端口` 即可联网
4. 服务端默认还开共享入口 `19732`，别处用「账号=某客户端的 SOCKS5 端口、密码=该客户端 ID」也能借用这个客户端出网

日志写在运行目录 `logs/tunnelexit.log`，按天归档，默认保留 3 天

## 数据入口

两种入口都能让外部程序借用客户端所在网络出网：

| 入口 | 认证 | 用哪个客户端出网 |
| --- | --- | --- |
| 独立端口 | 无 | 端口固定属于一个客户端，按客户端 ID 与来源 IP 在 `socksPortBase` 起的范围内分配 |
| 共享入口 | 用户名密码 | 账号填某个客户端的 SOCKS5 端口，密码填该客户端 ID |

共享入口的凭据由服务端产出，客户端只当出口，不需要配置账号密码，也不连这个入口；`sharedPort` 设为 `0` 或 `TUNNELEXIT_SHARED_PORT=0` 即关闭。客户端 ID 等同口令，日志与 `clients.json` 不要外传

## 配置

先读运行目录下的 `server.json` 或 `client.json`，再用环境变量覆盖；`TUNNELEXIT_APP_DIR` 指定运行目录

### 服务端

| 字段 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `port` | `TUNNELEXIT_PORT` | 9733 | 隧道端口，登录与预建空闲连接共用 |
| `socksHost` | `TUNNELEXIT_SOCKS_HOST` | 0.0.0.0 | SOCKS5 监听地址，独立端口与共享入口共用 |
| `socksPortBase` | `TUNNELEXIT_SOCKS_PORT_BASE` | 19733 | 独立端口范围起点 |
| `socksPortCount` | `TUNNELEXIT_SOCKS_PORT_COUNT` | 2500 | 独立端口范围数量，用满后拒绝新客户端 |
| `sharedPort` | `TUNNELEXIT_SHARED_PORT` | 19732 | 共享入口端口，`0` 表示关闭 |
| `poolSize` | `TUNNELEXIT_POOL_SIZE` | 16 | 每个客户端的空闲连接数 |
| `nodeKeepDays` | `TUNNELEXIT_NODE_KEEP_DAYS` | 0 | 节点记录保留天数，`0` 表示不删除 |
| `webHost` / `webPort` / `webPath` | `TUNNELEXIT_WEB_*` | 127.0.0.1 / 9732 / / | 节点展示页的监听与挂载路径 |

### 客户端

| 字段 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `serverHost` | `TUNNELEXIT_SERVER` | 127.0.0.1 | 服务端地址 |
| `port` | `TUNNELEXIT_PORT` | 9733 | 服务端隧道端口，与服务端一致 |
| `serverKey` | `TUNNELEXIT_SERVER_KEY` | 空 | 服务端公钥 PEM 文本，未填或填错无法连接 |
| `id` | `TUNNELEXIT_CLIENT_ID` | 首次运行生成 | 客户端唯一 ID，也是共享入口的密码 |
| `name` | `TUNNELEXIT_CLIENT_NAME` | 主机名 | 客户端名称，只进服务端日志与节点记录 |
| `poolSize` | `TUNNELEXIT_CLIENT_POOL_SIZE` | 16 | 空闲连接数 |
| `webHost` / `webPort` / `webPath` | `TUNNELEXIT_WEB_*` | 127.0.0.1 / 7003 / / | 配置管理页的监听与挂载路径 |

`TUNNELEXIT_GEOIP_FILE`、`TUNNELEXIT_GEOIP_FILE_V6` 指向不存在的文件即关闭对应地址族的归属地展示；`TUNNELEXIT_LOG_KEEP_DAYS=0` 只走标准输出

## 界面

- 服务端 `http://127.0.0.1:9732/`：匿名节点展示页，不含来源 IP 与客户端名
- 客户端 `http://127.0.0.1:7003/`：配置管理页，改地址、端口、公钥并看日志，保存即生效

两个界面默认只监听本机，对外开放时把 `webHost` 改成 `0.0.0.0`：服务端展示页是匿名的，客户端配置页应同时设 `TUNNELEXIT_WEB_TOKEN` 口令；`webPath` 可把界面挂到子路径下

## 工作原理

```mermaid
sequenceDiagram
    participant C as 客户端
    participant S as 服务端
    participant X as 外部程序
    participant T as 目标资源
    C->>S: TLS 连接并发送登录帧（ID、名称、版本、复用能力）
    S->>C: 登录结果（SOCKS5 端口、共享入口端口、池大小）
    S->>C: 补池请求
    C->>S: 预建空闲数据连接（首帧上报客户端 ID）
    X->>S: SOCKS5 CONNECT
    Note over S: 独立端口直接归属该会话<br/>共享入口按账号查端口、按密码比对客户端 ID
    S->>C: 在空闲连接上下发建流指令（目标、压缩、复用）
    C<<->>T: 本机网络拨号，建立后双向收发
    C->>S: 回告建连结果
    S<<->>X: 应答 SOCKS5，之后双向转发数据
```

- 隧道端口只接受 TLS 连接，登录帧与数据帧都在加密通道里；首帧决定这条连接是登录连接还是预建空闲连接
- 空闲连接池由服务端驱动，数据连接转数据通道后不再回池；多条流可复用到少量载体连接上，建流成功后可选 flate 压缩，协商失败回退独立连接
- 客户端 ID 与来源 IP 共同构成身份：同 ID 从原地址重连接管旧会话并复用端口，来自其他地址的同 ID 登录被拒绝
- 端口与上下行流量落盘到 `clients.json`，重启后端口不变；客户端只按公钥比对服务端身份，公钥不对时保持进程并每小时重试

## 交付形态

- NAS 套件：飞牛 `.fpk`、群晖 `.spk`，arm64 与 x86_64，一个包只装一个角色
- OpenWrt `.ipk`：x64 与 arm64，服务端包带 LuCI 状态页，客户端包带配置页入口
- Android `.apk`：仅客户端，arm64-v8a，内置客户端与前台服务
- 通用 `.zip`：Windows、Linux、macOS、FreeBSD 便携包，一个包同时含两个角色与各自的配置

服务端包以 `tunnelexit-` 开头，客户端包以 `tunnelexit-client-` 开头；套件把配置与日志放在卸载后仍保留的目录。含服务端的包附带离线归属地库（约 47 MB），flash 紧张时用 `TUNNELEXIT_SKIP_GEOIP=1` 全部跳过

## 构建与测试

需要 PowerShell 7 与 Go；Android 另需 JDK 21、Android SDK 与 NDK，飞牛套件需 `fnpack.exe`（脚本自动下载）

```powershell
./build.ps1                                  # 交互选择平台
./build.ps1 -Only zip,fnos,synology,openwrt  # 指定平台
```

产物在 `dist/`，版本号取自 `common/version`。飞牛套件用本机 `platforms/fnos` 下的 `developer.crt` 与 `developer.key` 签名，凭据不进版本库，缺失时打未签名包，仅本地测试可用。只编译本机程序并跑测试：

```bash
cd common
go build -o tunnelexit-server ./cmd/server
go build -o tunnelexit-client ./cmd/client
go vet ./...
go test ./... -timeout 300s
```

`common/test/` 覆盖协议帧编解码、SOCKS5 握手（无认证与账号密码两种）、端口分配与流量统计持久化、界面接口，以及通过公开 API 驱动服务端与客户端的端到端链路。开发前先读 `AGENTS.md`
