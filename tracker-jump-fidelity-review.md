# Tracker 练习与片段导出保真跳转技术评审

## 1. 评审结论

建议采用“**检查点恢复活引擎**”作为练习与跳后调音的主方案，采用“**磁盘分段 PCM + 时间索引**”作为只读片段导出和已算前缀复用方案。两者共用同一套时间轴坐标、歌曲配置指纹和尾段一致性校验。

在本仓库当前的 `Advance()` / `Render()` 分离模型下，只调用 `Advance()` 不能得到可听意义上的完整恢复状态：它能恢复排序、效果内存、BPM、pattern loop 和待触发动作，但不会推进 PCM 采样位置、滤波器状态和渲染期 voice tick。实测该路径的目标尾段与连续渲染参考全部采样不同。

题目指定坐标按本仓库可观察的 `Position{Order, Row, Tick}` 对齐时，目标点为：

- 第二次出现 `(Order=0, Row=2, Tick=1)` 后，目标块内偏移 113 个输出帧；
- 44100 Hz、双声道、16-bit little-endian 下，零基立体声音频帧号为 **13279**；
- 交错 PCM 字节偏移为 **53116**；
- 输出帧时钟时间约为 **0.301111 s**。

这个坐标依赖 `T11` 已把 BPM 从 125 推进到 127、以及仓库用整数 tick duration 计算块长的行为。不能简单按 `3 行 × 3 tick × 882 + 113` 计算。

本次验证使用临时 Go 探针直接走仓库真实 MOD→S3M 转换和 `machine` 渲染器；探针只修改内存中的转换后 pattern，保留 `test/ode_to_protracker.mod` 及其样本配置。探针验证后已删除，产品代码未修改。删除探针后，`go test ./format/s3m/load ./format/mod ./player/machine` 通过；临时探针存在时完整 `go test ./...` 也全部通过。

## 2. 验证对象与样本配置

目标文件：[ode_to_protracker.mod](/workspace/test/ode_to_protracker.mod)

- 大小：23966 bytes
- SHA-256：`bff2c1ccb0370b36d9c21cd075386297b98dc2c775da31d142190e73f7266943`
- 格式：`M.K.`，4 声道 ProTracker MOD

二进制头和加载后对象均确认，最长 PCM 乐器是样本槽 3：

| 项目 | 实测值 |
|---|---:|
| 名称 | `This MOD was made only` |
| MOD 长度字段 | 1843 words，即 3686 bytes / 3686 个 8-bit 单声道采样帧 |
| 转换后 `Sample.Length()` | 3686 frames |
| FineTune 字节 | `0x00` |
| 转换后 C2 速率 | 8363 Hz |
| 默认音量 | 55（`0x37`） |
| Loop | 无循环 |
| 验证用音符 | S3M note `0x40`，即仓库语义 C4 / semitone 48，乐器 ID 3 |

第二长的样本槽 4 为 1658 words / 3316 frames，因此样本槽 3 确实是最长 PCM 乐器。

指定 pattern 按仓库内部 S3M 行命令编码构造：

| Pattern 行 | 声道 0 | 声道 1 |
|---:|---|---|
| 0 | C4 + instrument 3，起音 | 空 |
| 1 | 空 | `SB0`：设置 pattern loop start |
| 2 | `E01`：S3M E 命令，Portamento Down 参数 1 | 空 |
| 3 | `T11`：T 命令，高 nibble=1 表示 tempo slide-up，低 nibble=1 | `SB2`：pattern loop end，count=2 |
| 4 | 空 | 空 |

这里的 `SB0`、`SB2`、`E01`、`T11` 是本仓库 S3M 行格式化器使用的“命令字母 + 两位 hex 参数”形式。MOD 加载器会把原始 MOD 的 `E60/E62` 一类特殊命令转换成 S3M `SB0/SB2`；本评审的时序结论基于上述内部命令语义。若产品希望把 `E01` 解释为原始 MOD 的 `E01` fine portamento up，则它会被转换为另一组 `F,F1` 命令，音频音高轨迹不同，但目标帧号只受 `T11` 造成的 BPM/块长影响，帧坐标仍为 13279。

## 3. 精确演奏时刻与帧坐标

仓库的时间计算位于 [basesong.go](/workspace/format/common/basesong.go:92)：

```text
tickDuration = 2500ms / BPM
SamplesLen   = int(44100 * tickDuration.Seconds())
```

在 BPM 125 时，一个 tick 为 20 ms，每个渲染块为 882 个立体声音频帧。`T11` 的实测效果是：

1. 第一次到达 row3 tick0 时，`T11` 在 tick 0 不做滑速；
2. row3 tick1 时 BPM 125→126；
3. row3 tick2 时 BPM 126→127；
4. 第二次循环到 row3 后，tick1/tick2 再把 BPM 推到 128、129。

关键探针日志如下。块号与驱动循环中的 `Advance()+Render()` 次序一致；`Pos` 是本次 `Advance()` 后、随后 `Render()` 使用的引擎位置。

| 调用/块 | Advance 后位置 | 块帧数 | 块起始帧 | 说明 |
|---:|---|---:|---:|---|
| 6 | `0:2:1` | 882 | 5292 | 第一次出现 row2 tick1 |
| 7 | `0:2:2` | 882 | 6174 | row2 末 tick |
| 8 | `0:3:0` | 882 | 7056 | row3 开始，行文本含 `T11` 与 `SB2` |
| 9 | `0:3:1` | 882 | 7938 | `T11` tick0 不调速 |
| 10 | `0:3:2` | 874 | 8820 | BPM 已变 126；整数 duration 使块长为 874 |
| 11 | `0:1:0` | 868 | 9694 | `SB2` 首次循环，回到 row1；BPM 127 |
| 14 | `0:2:0` | 868 | 12298 | 第二次进入 row2 |
| **15** | **`0:2:1`** | **868** | **13166** | **第二次出现目标状态** |
| 16 | `0:2:2` | 868 | 14034 | 第二遍 row2 末 tick |
| 17 | `0:3:0` | 868 | 14902 | 第二次到达 row3 |
| 19 | `0:3:2` | 861 | 16638 | BPM 128 |
| 20 | `0:1:0` | 854 | 17499 | 再次 pattern loop；BPM 129 |

因此推荐的验收坐标是：

```text
targetFrameZeroBased = block15.startFrame + 113
                     = 13166 + 113
                     = 13279
targetByteOffset     = 13279 × 2 channels × 2 bytes
                     = 53116
```

目标尾段取 2048 帧，即 8192 bytes，跨越 block15 剩余部分、block16 和 block17，足以验证连续块边界。

还有一个必须在实现前固定的坐标约定：当前循环中，`Advance()` 会先执行当前 tick 的效果并把 `Position.Tick` 加一，边界时还会执行下一行 `RowStart`；随后 `Render()` 的回调元数据使用更新后的位置。若产品把“row2 tick1 的演奏区间”定义为效果实际在 `tick=1` 执行、对应第 16 个渲染块，则坐标会是 `14034 + 113 = 14147` 帧、字节偏移 56588。评审建议直接采用引擎状态/回调元数据坐标 `13279`，并在时间轴索引中同时保存 `AfterAdvancePosition`、`RenderBlockIndex`、`BlockStartFrame` 和 `IntraBlockOffset`，避免两套坐标混用。

## 4. 三种定位路径的实测比较

所有路径都使用同一首内存构造 song、同一采样配置、44100 Hz、双声道和 s16le 输出。参考尾段从帧 13279 开始取 2048 帧。

| 路径 | 做法 | 尾段结果 | 结论 |
|---|---|---|---|
| 冷起点/完整音频预卷 | 新建引擎，从 row0 连续 `Advance()+Render()` 到目标之后；两次独立运行 | 两次尾段 SHA-256 前缀均为 `08aaf7dbc3d15dc7…`，逐字节相同 | 确定性参考；也是检查点生成所需的完整前缀 |
| 仅推进 | 连续 16 次 `Advance()` 到达第二次 `(0,2,1)`，期间不调用 `Render()`；之后从 block15 开始渲染并切到偏移 113 | 尾段 SHA 前缀 `d4569c2059d49ebc…`；4096 个 int16 交错采样全部不同，最大差 8936，RMS 差 0.1058 | 不能保真恢复音频状态 |
| 完整音频预卷后继续 | 与冷连续路径相同，但用于证明前缀渲染可复现目标状态 | 与冷参考逐字节一致 | 可作为检查点快照的生成过程或无快照时的有界重建 |

参考尾段统计：

- 左声道峰值 2408，RMS 0.02198；
- 右声道峰值 782，RMS 0.00713。

仅推进路径尾段统计：

- 左声道峰值 7110，RMS 0.14287；
- 右声道峰值 2310，RMS 0.04641。

它之所以更响，是因为新引擎的 PCM voice 仍位于样本开头附近，没有经历前 15 个渲染块的采样位置推进、插值、滤波器状态和 voice tick 更新。`Advance()` 本身只证明排序状态到达目标，不证明音频引擎状态到达目标。

### 跳后通道音量验证

在完整预卷到达目标状态后，通过泛型 `machine.Machine` 接口对声道 0 调用 [SetChannelMixingVolume](/workspace/player/machine/machine_channel.go:78)：

- 设置 `FineVolume(0)` 后，从目标帧开始的 2048 帧尾段全部为 0，峰值和 RMS 均为 0；
- 设置 `FineVolume(0x40)`，即 `64/127 ≈ 0.50394`，实测尾段左/右峰值比例约 `0.5037`，RMS 比例约 `0.5036`，与设定增益一致；差异来自 16-bit 量化和滤波器瞬态；
- 在更后面的块边界再次调整音量，后续连续渲染仍正常。

这证明恢复后的对象仍是同一个活引擎控制面，通道混音音量可以在跳转后立即生效，不需要重新加载歌曲或重启渲染链。

## 5. “完整恢复状态”的定义

保真跳转的恢复点不能只保存 `(order,row,tick)`。一个可字节级复现后续输出的检查点至少包含以下状态。

### 5.1 歌曲与配置指纹

- 原始文件 SHA-256、格式、加载器版本和模块元数据；
- `feature` 集合，特别是 native sample conversion、ignore unknown effect、song loop count、quirks profile；
- 输出采样率、声道数、stereo separation、样本格式；
- 每个乐器/样本的 ID、原始采样配置、转换格式、循环模式和速率；
- 音频渲染相关的确定性参数和随机源状态。

检查点不应内嵌整份采样 PCM；采样属于不可变 song 层，恢复时用同一加载配置重新取得。测试文件的样本槽 3 配置已按上述方式保留。

### 5.2 排序与全局状态

- `ticker.current`：Order、Row、Tick；
- `ticker.next.row/order` 待生效跳转；
- song loop detect map 和计数；
- `bpm` 与 speed/tempo 字段；本仓库命名中 `m.tempo` 实际是每 row tick 数，`m.bpm` 决定 tick 时长；
- global volume、machine mixing volume、synth/sample volume；
- 每个声道的 pattern loop `Start/End/Total/Count`。

题目中的 `SB0/SB2` 会修改声道 1 的 pattern loop 状态；只恢复行号而不恢复这些字段，会改变第二次循环后的走向。

### 5.3 声道与效果内存

- channel enabled/muted；
- S3M/MOD effect memory：porta、vibrato、tremolo、sample offset、tempo increase/decrease、last nonzero、tremor；
- 当前和目标 period、period delta、portamento 目标；
- channel volume、mixing volume、volume delta、mute/active；
- pan position、pan delta；
- vibrato/tremolo/panbrello oscillator 位置和波形状态；
- envelope 位置和值；
- pending `NewNoteInfo`、`ActionTick`、`Target`、`TriggerNNA`；
- previous instrument、period、semitone；
- NNA 动作和 past notes/virtual voices。

MOD 转换出的 4 声道系统 `MaxPastNotesPerChannel=0`，本夹具没有 past note；但方案接口应覆盖 S3M/IT 的 past notes，因为目标是 30 分钟通用 Tracker 曲库。

### 5.4 渲染和语音状态

- PCM sampler 的整数样本位置与小数相位 `sampling.Pos{Pos, Frac}`；
- sample loop key-on、loop enabled、sustain/whole loop 状态；
- voice KeyModulator 的 `keyOn/prevKeyOn/deferredUpdates`；
- Vol0 optimization 的连续零音量行数；
- instrument voice filter 和 channel output filter 的系数与延迟状态；本夹具启用了 MOD 转换带来的 Amiga LPF；
- OPL2 chip 寄存器状态仅在 OPL2 乐器时需要；本 MOD 是 PCM，不涉及；
- 每个 active voice 的 instrument 指针/ID、当前周期和最终音量/声像状态；
- past note 克隆 voice 的同类状态。

不应保存一次性 `PremixData`、mix buffer、音频设备 buffer 或回调 channel；这些是每 tick 重建的瞬态数据。

## 6. 方案 A：检查点 + 活引擎续演

### 6.1 接入结构

在现有 `machine.Machine` 之上增加一个 `SeekController`，拥有唯一引擎和渲染 goroutine：

1. 用同一歌曲文件和 features 加载 `song.Data`；
2. `machine.NewMachine` 创建活引擎；
3. 建立 `TimelineIndex`：顺序执行确定性推进，记录每个 tick 块的 `Position`、`SamplesLen`、起止输出帧和效果引起的 BPM 变化；
4. 冷首次远跳时，从起点按正常循环渲染到目标锚点，同时生成检查点和可选磁盘 PCM 段；
5. 重复定位命中检查点时，创建同配置新引擎并调用显式 `Snapshot/Restore`，然后继续普通 `Render()` 循环；
6. UI 的 mute、channel mixing volume、pan 等命令通过单线程命令队列作用于恢复后的引擎；
7. 导出和实时播放共用恢复后的引擎，只是消费者分别写文件或音频设备。

当前根包 [playback.go](/workspace/playback.go:9) 的 `Playback` 接口没有 seek、snapshot 或通道音量方法；[machine.go](/workspace/player/machine/machine.go:153) 的 `NewMachine` 返回 `MachineTicker`，而完整控制方法在泛型 `machine.Machine` 接口上。接入时应暴露一个稳定的应用层 facade，避免调用方直接断言五层泛型类型。

### 6.2 检查点相位和目标帧处理

推荐在“一次 `Advance()` 已完成、对应 `Render()` 尚未调用”的相位做检查点。对本题目标，就是第 15 次循环后的 `P=(0,2,1)`。此时前 15 个渲染块已经把 voice 推进到 block15 的起点，检查点包含完整音频状态。

恢复后：

1. 调用 `Restore(C)`；
2. 渲染 block15，得到 868 帧；
3. 导出/播放从该块的第 113 帧开始，即丢弃/跳过前 113 帧；
4. 将剩余 755 帧作为目标片段的第一段；
5. 后续继续 `Advance()+Render()`，块边界天然连续。

这种“渲染完整 tick 块、再切 intra-block offset”的做法保持引擎状态与块时序一致。直接只渲染 755 帧会改变采样位置推进量与 tick 调度的关系，不建议作为第一版。

### 6.3 检查点存储和 64 MiB 上限

检查点使用版本化二进制 DTO，而不是序列化整个泛型 `machine` 或依赖未导出字段。建议布局：

```text
<cache-root>/tracker-checkpoints/<song-hash>/<config-hash>/<checkpoint-id>.ckpt
```

每个检查点包含 header、歌曲配置指纹、排序状态、通道状态、voice/sampler/filter 状态和 CRC。压缩后写入磁盘；内存中只保留 LRU 热检查点。

建议预算：

- 热检查点解码缓存：≤ 32 MiB；
- 渲染块、切片和命令队列：≤ 8 MiB；
- 检查点读写/压缩缓冲：≤ 8 MiB；
- 为 Go runtime 和音频 ring 预留余量，seek 子系统额外驻留硬上限 64 MiB。

缓存按序列化后的字节数记账，超过预算时 LRU 淘汰到磁盘。对于本 4 声道 MOD，状态 DTO 预期为 KB 到数十 KB 量级；仓库自带 fileload 示例完整渲染原始 MOD 时，`/usr/bin/time` 测得最大 RSS 约 11 MB。对 32 声道、带 envelope/past notes 的 S3M/IT，单个检查点可能达到数百 KB；即使按 1 MB/个保守估计，64 MiB 也可容纳约 64 个热检查点。

### 6.4 前缀复用和重算界限

- 精确目标检查点命中：恢复状态为 O(检查点大小)，之后只渲染请求尾段；
- 粗粒度行/order 检查点命中：恢复最近边界后，重放有界 tick 后缀。一个 row 的 nominal 上限可按 `speed × tickFrames` 估计；speed=3、BPM125 时一行只有 `3×882=2646` 帧，约 60 ms、10.6 KB s16 stereo；
- 冷首次远跳：必须从歌曲起点顺序推进并渲染到目标，时间随歌曲长度线性增长，但这正是题目允许的等待；
- 同一歌曲、同一配置的重复定位优先复用精确检查点和 TimelineIndex，不再从头计算。

对 30 分钟、44100 Hz、立体声 16-bit 完整 PCM，理论大小为：

```text
1800 × 44100 × 2 × 2 = 317,520,000 bytes ≈ 302.81 MiB
```

检查点方案不需要把这段 PCM 放入内存。实测原始 `ode_to_protracker.mod` 的示例渲染了 83.13 s 音频，进程墙钟约 2.61 s（含编译后启动和文件输出），可作为该仓库渲染速度的量级参考；30 分钟曲目的冷跳耗时必须在目标硬件和真实通道/效果复杂度下复测，不能直接把该 MOD 的倍率当作 SLA。

### 6.5 优缺点

优点：

- 恢复后仍是活引擎，可继续 pattern/effect 演进；
- 可调用现有 `SetChannelMixingVolume`、mute、pan 等控制；
- 重复跳转只恢复状态或重放很短后缀；
- 内存可通过 LRU 和磁盘检查点严格限制；
- 不依赖固定混音结果，适合练习、逐声道调音和交互式循环。

主要成本和风险：

- 当前仓库没有 snapshot/restore API，需要跨 machine、channel、voice、component、filter 增加版本化状态；
- 状态遗漏采样小数位置、滤波器延迟、oscillator/RNG 或 past notes 时，会产生听感差异；
- 检查点必须绑定歌曲和加载配置指纹，版本升级后应失效或迁移。

## 7. 方案 B：磁盘 PCM + 时间索引（只读导出）

### 7.1 完整接入方式

对只读片段导出，第一次渲染时把最终混合结果写成 44100 Hz、双声道、s16le 分段 PCM 或带 WAV 头的分段文件。每个段配合 sidecar 索引记录：

- 歌曲哈希和渲染配置哈希；
- 采样率、声道数、位深、字节序；
- 段文件路径、段内起始帧、帧数、字节偏移；
- 每段对应的 `Order/Row/Tick`、BPM/speed 和引擎块边界；
- 渲染时的 loop policy、音量和 quirks 配置。

跳转目标帧 T 时，通过索引找到包含 T 的段，按交错字节偏移 `T×4` 用 `pread`/`ReadAt` 读取请求帧数。导出 WAV 时写入标准 44-byte WAV header；内部缓存可使用裸 PCM，避免重复解析头。

建议分段按固定时长或音乐边界：

- 60 秒裸 PCM 段约 `10,584,000 bytes ≈ 10.09 MiB`；
- 30 分钟全曲约 30 个一分钟段、总计约 302.81 MiB；
- 也可按 order/pattern 分段，使索引与 Tracker 位置更自然。

内存中不要把全曲 PCM 读入 `[]byte`。使用流式写缓冲、有限读窗口和 LRU 段句柄；例如写缓冲 1 MiB、读窗口 8–16 MiB、索引按需加载，seek 子系统额外驻留可控制在 64 MiB 内。操作系统 page cache 不算应用显式缓存，但仍应避免一次性 mmap 整个 303 MiB 文件造成不可控 RSS。

### 7.2 重算与复用界限

- 冷首次远跳且磁盘没有前缀：顺序渲染到目标导出区间，同时写分段 PCM；等待可接受；
- 前缀段已存在：随机定位是索引查找加磁盘读取，不重新渲染；
- 重复导出同一区间：直接按字节切片，复杂度为导出长度 I/O；
- 修改全局/通道音量、效果配置或 loop 路径后，PCM 缓存键必须变化，否则会拿到旧混音；
- 若只缓存片段而没有连续前缀，不能把它当作引擎恢复点；PCM 本身不包含 Tracker 状态。

### 7.3 与跳后调音的关系

磁盘上的最终立体声 PCM 已经把通道音量、声像、滤波器和全局混音烘焙进采样，因此读取 PCM 后不能再通过 `SetChannelMixingVolume` 单独调整某个 Tracker 声道。

对“只读导出”这是可接受的：用户在导出前设定音量，导出路径用固定配置渲染一次。若产品要求导出时也能跳后调音，有两种完整做法：

1. 调音后回到方案 A 的活引擎渲染目标片段，再写 WAV；磁盘 PCM 只作为未调音前缀或波形缓存；
2. 存储按声道的 pre-mix/stem PCM 和必要的时间索引，在导出器中重新应用通道 gain/pan/global mix。该方案空间近似随声道数线性增长，且必须明确保存滤波前后阶段，否则不能等价替换活引擎。

因此，磁盘 PCM 方案最适合题目明确允许的“只读导出”，不适合单独承担交互式练习和跳后通道调音。

## 8. 方案对比与取舍

| 维度 | 检查点 + 活引擎 | 磁盘 PCM |
|---|---|---|
| 保真目标 | 恢复完整引擎状态，目标尾段可与连续渲染逐字节一致 | 对一次固定渲染的输出逐字节可复现 |
| 重复定位 | 命中检查点后恢复状态，或重放有界短后缀 | 索引定位 + 字节读取 |
| 跳转后继续演 | 支持 | 不支持，PCM 是静态音频 |
| 跳后通道混音音量 | 支持，现有 API 已验证 | 最终混音不支持；stem 或重新渲染才可 |
| 额外内存 | 快照 LRU + 小缓冲，可硬性 ≤64 MiB | 有界读写窗口，可 ≤64 MiB |
| 磁盘占用 | 每个检查点 KB–MB；可保留少量书签 | 30 分钟立体声 PCM 约 303 MiB/版本 |
| 冷首次成本 | 完整前缀渲染一次并生成检查点 | 完整前缀渲染并写盘一次 |
| 实现复杂度 | 高，需要完整状态序列化/恢复 | 中低，需要分段、索引和 WAV 封装 |
| 主要风险 | 状态快照不完整或配置指纹不匹配 | 配置/音量变化导致缓存过期；无法交互 |
| 最适用场景 | 练习、循环、调音、反复跳转 | 片段导出、波形预览、只读分享 |

推荐落地顺序：

1. 先实现统一时间轴坐标和 `TimelineIndex`，把 `Position`、输出帧、块长和配置指纹绑定；
2. 为 `machine` 增加版本化 `Snapshot/Restore`，先覆盖 MOD/4 声道 PCM 路径，再扩展 S3M/IT、past notes、envelope、OPL2；
3. 用本评审的 5-row fixture 建立回归测试：冷连续参考、检查点恢复尾段逐字节相等、Advance-only 不等、跳后音量比例和静音断言；
4. 增加磁盘分段 PCM/WAV 导出和索引，用“磁盘读出尾段 vs 活引擎连续尾段”的哈希一致性作为验收；
5. 最后加入 LRU 字节预算、磁盘淘汰、冷跳转进度和性能基线。

## 9. 建议的验收测试

至少需要以下自动化检查：

1. **坐标测试**：构造题目 pattern，断言第二次 `(0,2,1)` 出现在第 15 次 `Advance()` 后，block15 起始帧为 13166，目标帧为 13279、字节偏移为 53116。
2. **连续尾段测试**：从帧 13279 渲染/提取至少 2048 帧，尾段跨越至少两个 tick 块和一次 BPM 块长变化。
3. **检查点等价测试**：同一配置下，冷连续渲染尾段与“生成检查点→新引擎恢复→渲染”的尾段必须逐字节相同。
4. **反例测试**：只 `Advance()` 不渲染的路径不得被标记为保真恢复；其输出应与参考不同，并可作为文档化约束。
5. **调音测试**：恢复后设置声道 0 `FineVolume(0x40)`，稳定段 RMS/峰值比例应接近 `64/127`；设置 0 后目标窗口应为静音。
6. **磁盘 PCM 测试**：写盘后按索引从字节 53116 读取 2048 帧，与实时参考尾段哈希一致；WAV 头字段为 44100/2/16-bit。
7. **资源测试**：构造重复跳转和 LRU 压力，确认 seek 子系统记账驻留不超过 64 MiB；记录冷首次远跳、检查点恢复和磁盘读取的 p50/p95 耗时。

## 10. 最终评审意见

该需求在当前代码库上可行，且不应把“推进到相同 row/tick”误当成“恢复完整演奏状态”。主路径应使用检查点保存排序、效果、voice、采样位置和滤波器状态，恢复后继续调用真实 `machine.Render()`，从而保留 pattern 循环演进和通道混音音量控制；64 MiB 内存上限可以通过磁盘检查点 + 字节记账 LRU 满足。磁盘 PCM 方案是只读片段导出的最低风险实现，复用已渲染前缀并按帧字节偏移切片，但其本身不能提供跳后单通道调音或继续 Tracker 演奏。两套方案共用时间轴和字节级一致性验收，即可覆盖练习与导出两类场景。
