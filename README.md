# energy-ops

储能电池舱协同运维后端。围绕 **储能电池舱、风电光伏场站、黑启动控制屏** 三处实体，
由调度值班员、运维班组长、巡检员与电池厂家工程师协同完成 **日常巡检、异常上报、维修派单、
并网验收** 四类流程。

服务默认监听 **51914** 端口，使用 Go 1.26，自包含、无外部依赖。

## 业务能力

- **异常上报**：电池舱温度越限报警后十分钟内定级并指派巡检员现场复核（超时拒绝定级）。
- **维修派单**：确认可修复故障即生成维修工单，班组长依据离网运行时长与发电预测锁定低谷检修窗口，
  自动避让同一设备上的黑启动演练与自动同期并网。
- **高风险双人签字**：涉及电池模组更换的高风险工单须调度中心与厂家工程师双人签字后方可开工。
- **区域轮转巡检**：巡检任务按区域每四小时自动轮转派发。
- **并发边界**：同一电池舱同一时段仅允许一张工单占用，后续工单排队等待窗口释放；两个班组争抢同一
  窗口时按故障等级优先、先到先得排序，落选班组自动顺延至下一可用时段。
- **失败恢复**：开工前若电池舱正处于离网保供状态，工单自动挂起并通知值班员重新评估；现场作业中断
  则回退至待派发状态并保留已上传的巡检照片与测量数据，避免重复劳动。

## 状态流

```
pending -> graded -> assigned -> verified -> window_locked -> [signed] -> in_progress -> completed
                                  \-> window_locked (occupy, 巡检)
pending -> assigned (dispatch, 巡检自动派发)
window_locked/signed -> queued (争抢失败排队) -> window_locked (promote, 窗口释放)
window_locked/signed/in_progress -> suspended (离网保供自动挂起) -> pending (重新评估)
in_progress -> interrupted -> pending (回退，保留数据)
```

## 项目结构

| 包 | 职责 |
|----|----|
| `internal/domain` | 领域实体：工单、电池舱、共享类型 |
| `internal/state` | 工单状态机：合法迁移与守卫（定级时限、双人签字） |
| `internal/store` | 持久化：内存存储 + JSON 快照，防御性克隆 |
| `internal/config` | 运行配置加载（JSON，带默认值） |
| `internal/service` | 应用编排：派单、窗口锁定、并发抢占、自动挂起、失败恢复 |
| `internal/httpapi` | HTTP 接入层（标准库 `net/http`） |
| `internal/scheduler` | 后台任务：四小时轮转 + 排队晋升恢复扫描 |
| `cmd/server` | 入口 |

## 启动方式

```bash
go run ./cmd/server
# 或带配置
ENERGYOPS_CONFIG=./config.json go run ./cmd/server
```

配置文件 `config.json` 字段（均可省略，使用默认值）：

| 字段 | 默认 | 说明 |
|------|------|------|
| `http_addr` | `:51914` | 监听地址 |
| `rotation_interval` | `4h` | 巡检轮转周期 |
| `promote_interval` | `1m` | 排队晋升扫描周期 |
| `low_valley_threshold` | `0.3` | 低谷发电阈值 |
| `maintenance_duration` | `2h` | 检修窗口时长 |
| `data_path` | `""` | 状态快照路径，空则仅内存 |

## 主要接口

| 方法 路径 | 说明 |
|----------|------|
| `POST /api/cabins` | 注册电池舱 |
| `GET /api/cabins` | 列出电池舱 |
| `POST /api/cabins/{id}/status` | 设置电池舱状态（含离网保供） |
| `POST /api/alarms` | 上报温度越限报警，生成待派发工单 |
| `POST /api/orders/{id}/grade` | 定级 |
| `POST /api/orders/{id}/assign` | 指派巡检员 |
| `POST /api/orders/{id}/verify` | 现场复核（照片、测量数据） |
| `POST /api/orders/{id}/window` | 锁定检修窗口 |
| `POST /api/orders/{id}/sign` | 高风险双人签字（role: dispatcher/engineer） |
| `POST /api/orders/{id}/start` | 开工（离网保供时自动挂起） |
| `POST /api/orders/{id}/interrupt` | 中断作业 |
| `POST /api/orders/{id}/rollback` | 回退至待派发（保留数据） |
| `POST /api/orders/{id}/complete` | 完工并释放窗口 |
| `POST /api/orders/{id}/cancel` | 取消 |
| `GET /api/orders` | 列出工单 |
| `GET /api/orders/{id}` | 查看工单 |
| `POST /api/reservations` | 登记黑启动演练 / 同期并网窗口 |
| `POST /api/inspections/rotate` | 手动触发区域轮转 |
| `GET /api/health` | 健康检查 |

示例：

```bash
curl -s -X POST :51914/api/cabins -d '{"id":"cabin-a","name":"1号舱","region":"zone-a"}'
curl -s -X POST :51914/api/alarms -d '{"cabin_id":"cabin-a","temperature":63,"actor_id":"d1"}'
```

## 测试

```bash
go test -timeout=120s -count=1 ./...
```

覆盖正常路径、错误路径、状态迁移、并发抢占与取消、失败恢复（快照持久化、崩溃后排队晋升恢复）。
不依赖任何运行中的外部服务。

## Docker

```bash
# 单架构
docker build -t energy-ops .
docker run --rm -p 51914:51914 energy-ops

# 多架构（amd64 + arm64）
docker buildx build --platform linux/amd64,linux/arm64 -t energy-ops . --load
```

镜像两段构建：`golang:1.26-bookworm` 编译静态二进制，`scratch` 运行阶段仅保留可执行文件并 `EXPOSE 51914`。
