# IT 乐器转内部 PCM：块边界跳变、立体声错位与降调诊断

调查日期：2026-12-07（Asia/Shanghai）  
仓库基线：`c158c93`（与 `v1.5.0` / `upstream/main` 的 `7d1122e` 同树）  
诊断器：[`diagnostics/itpcm_audit`](./itpcm_audit)  
复现入口：[`diagnostics/run_audit.sh`](./run_audit.sh)

本次只构造样本、运行现有链并留存证据；没有修改 `format/it`、`voice/pcm`、`instrument` 或播放机生产代码，也没有实现修复。

## 结论先行

观测到的三类现象对应三个相互独立的生产阶段缺陷；立体声压缩时还会发生通道布局与块解码错误的耦合放大。

1. **立体声降调是速率元数据被错误减半。**  
   [`format/it/load/instrument.go:495`](../format/it/load/instrument.go:495) 在写入正确的 `C5Speed=8363` 后，仅因 sample header 的 stereo 标志就执行 `ii.SampleRate /= 2.0`。所有立体声用例的内部速率都变成 `4181.5 Hz`，相对 C5 标准低 `1200 cents`，即正好低一个八度。该问题发生在样本值读取之后、重采样步长计算之前，与压缩算法和声道排列无关。

2. **立体声错位是 IT 2.14+ 的分平面存储被当成 LRLR 交错读取。**  
   标准 IT 2.14/2.15 立体声样本按 `L[0..N-1]` 然后 `R[0..N-1]` 分平面存放；OpenMPT 的格式选择也明确使用 `SampleIO::stereoSplit`。当前链只把 `numChannels` 设为 2，而 [`voice/pcm/reader.go:14`](../voice/pcm/reader.go:14) 按交错帧计算偏移 `pos * channels * bytesPerSample`。中间没有 deplanarize 或 planar sample 适配。未压缩立体声第 0 帧即可证明：代码读到的右声道值实际是左平面第 1 个样本。

3. **块边界音色跳变来自 IT214/IT215 块内 delta 状态被错误地当成全局 delta。**  
   当前 [`uncompress8IT214`](../format/it/load/instrument.go:539) / [`uncompress16IT214`](../format/it/load/instrument.go:640) 没有按块头 `compressedSize` 建立精确边界，还用剩余输入字节数推算块样本数；解压后调用方又无条件执行一次全局 [`deltaDecode`](../format/it/load/instrument.go:749)。标准 IT214 是“每块一次 delta、每块重置积分器”；IT215 是“每块两次 delta、两次积分”。当前链缺少块重置和 IT215 的第二次积分，因此：
   - IT214 单声道在第二个压缩块起点产生固定偏移，形成块边界台阶/跳变；
   - IT215 单声道从第 1 个样本开始就得到一阶差分而非原始 PCM；
   - 合法的多块立体声压缩流会让解码器跨平面/跨块误读，部分用例直接 panic：`Illegal bit width ...`。

这些原因可以独立复现；用户听到的复合症状是它们在同一条链上叠加，而不是损坏输入、位深归一化或混音/插值效果造成的。

## 可复算材料

完整运行：

```bash
./diagnostics/run_audit.sh
```

也可以分步运行：

```bash
go run ./diagnostics/itpcm_audit --encoder-profile reference --out diagnostics/out
python3 diagnostics/verify_reference.py

go run ./diagnostics/itpcm_audit --encoder-profile fixed --out diagnostics/out-fixed
IT_PCM_AUDIT_OUT=diagnostics/out-fixed python3 diagnostics/verify_reference.py

go test ./...
```

关键产物：

- [`diagnostics/out/reports.json`](./out/reports.json)：12 个主用例的 parser、converter、rate、逐帧比较、native feature 和首次渲染冒烟数据。
- [`diagnostics/out/summary.csv`](./out/summary.csv)：矩阵汇总。
- [`diagnostics/out/matrix-table.md`](./out/matrix-table.md)：自适应宽度编码器结果表。
- [`diagnostics/out/traces/`](./out/traces)：每个用例全部帧的 `n,want_l,got_l,abs_l[,want_r,got_r,abs_r]`。
- [`diagnostics/out/files/`](./out/files)：实际交给 `itformat.IT.LoadFromReader` 的合法 `.it` 文件。
- [`diagnostics/out/payloads/`](./out/payloads)：写入 IMPS `SamplePointer` 的精确载荷。
- [`diagnostics/out/openmpt-reference-check.json`](./out/openmpt-reference-check.json)：系统 libopenmpt 独立加载和编码等价性检查。
- [`diagnostics/out-fixed/`](./out-fixed)：最小固定宽度控制编码器的同一套证据；该画像把块/delta 因果隔离得最干净。
- [`diagnostics/out/full-tests.log`](./out/full-tests.log)：本次基线 `go test ./...` 全部通过的日志。

诊断器内置两种 IT 压缩画像：

- `reference`：移植 OpenMPT 的块切分、宽度搜索、mode A/B/C 写码和 IT214/IT215 双重 delta 语义，生成紧凑标准流。
- `fixed`：每个块只使用一个合法宽度（8 位用 6 bit，16 位用 16 bit）并在块首发出宽度切换，用于排除复杂宽度自适应对当前解码器的干扰，单独观察块重置和 delta 积分。

两种画像都通过 libopenmpt 校验；结论在两个画像下一致。

## 构造的确定性样本

矩阵覆盖：

| 位深 | 帧数 `N` | 编码 | 声道 | 用例数 |
|---:|---:|---|---|---:|
| 8 bit signed LE | 33000 | raw / IT214 / IT215 | mono / stereo | 6 |
| 16 bit signed LE | 17000 | raw / IT214 / IT215 | mono / stereo | 6 |

每个位深的单声道控制使用左声道向量；立体声使用题目给定的左右向量，并按 IT 2.14+ 标准写成两个连续平面：

```text
L(n) = n mod 19 - 9
R(n) = 7 - n mod 13

8-bit payload:  L8[n] = int8(L(n)),                 R8[n] = int8(R(n))
16-bit payload: L16[n] = int16(1024 * L(n)),       R16[n] = int16(1024 * R(n))
```

数值范围均在合法 signed 范围内：8 位 L/R 分别为 `-9..9`、`-5..7`；16 位 L/R 分别为 `-9216..9216`、`-5120..7168`。

样本头与模块设置按“全音量、无循环、C5 基准”构造：

- IMPS：`C5Speed=8363`，`Length=N`，signed samples；16 位置 `0x02`，stereo 置 `0x04`，compressed 置 `0x08`；不置任何 loop/sustain/ping-pong 位。
- 音量：sample `Volume=64`、sample `GlobalVolume=64`（IT 0..64 满幅）；IMPI `GlobalVolume=128`（FineVolume 0..128 满幅）；模块 `GlobalVolume=128`、`MixingVolume=128`；`ChannelVol[0]=64`，加载器按 IT2+ 映射为 fine volume `128`。
- 模式：一个新格式 IMPI 乐器，`NoteSampleKeyboard[60] = {Note:60,Sample:1}`；一个一行 pattern，通道 0 写入 note `60`（C-5）、instrument `1`；order list 指向 pattern 0。
- 为精确追踪 C5 速率，文件置 `IMPMFlagLinearSlides`。IT linear 系统中 note 60 的 `Finetune = 60 * 64 = 3840`，正好等于 `C5SlideFines = 5 * 768`，所以周期转换器的频率倍率为 `2^0 = 1`。
- 无 envelope、无 autovibrato（VibratoRate/Depth/Sweep 均为 0）、无 pattern effect、无 loop；诊断比较发生在 mixer/pan/插值之前。

长度选择特意越过压缩块上限：8 位块上限为 `0x8000 = 32768` 样本，33000 帧包含 32768 + 232；16 位块上限为 `0x4000 = 16384` 样本，17000 帧包含 16384 + 616。

## 输入合法性与“损坏输入”排除

独立参考检查结果保存在 [`out/openmpt-reference-check.json`](./out/openmpt-reference-check.json) 和 [`out-fixed/openmpt-reference-check.json`](./out-fixed/openmpt-reference-check.json)：

- 12 个自适应画像文件和 12 个固定宽度控制文件均被系统 `libopenmpt.so.0`（OpenMPT 0.8.4）成功加载。
- `openmpt123 --info` 将 raw/IT214 识别为 `it (Impulse Tracker 2.14)`，将 IT215 识别为 `it (Impulse Tracker 2.15)`。
- 对同一位深、帧数、声道数，IT214 和 IT215 的 libopenmpt 浮点渲染与 raw 文件逐值相等：两套画像各 8 组比较全部 `identical_to_raw_render=true`、`max_float_delta=0.0`。
- Go 侧 `itfile.Read` 也能解析这些文件的 IMPM/IMPI/IMPS/pattern/pointer 结构；panic 发生在后续 playback 仓库自己的 `uncompress*IT214` 中，栈已记录在 `reports.json`。

因此，后续偏离不是由截断、错误 magic、错误指针、错误位宽或非标准编码造成。诊断器生成的 IT214/IT215 载荷符合参考解码器接受的块格式。

## 阶段追踪结果

### 1. 位深归一化正确，排除位深问题

默认 PCM reader 的归一化系数为：

```go
8-bit signed:  volume = int8(sample) / 128
16-bit signed: volume = int16(sample) / 32768
```

raw 单声道两个位深全部 33000/17000 帧逐帧精确匹配：

| 用例 | 最大绝对归一化误差 | 不匹配帧 |
|---|---:|---:|
| `8bit-33000f-raw-1ch` | `0` | 0 |
| `16bit-17000f-raw-1ch` | `0` | 0 |

又以 `feature.UseNativeSampleFormat(true)` 重跑整条加载链；native 路径保存 `volume.Matrix` 浮点值，不重新量化。其结果与默认 reader 完全同统计：raw 单声道最大误差仍为 `0`，所有用例的 mismatch 数与默认路径一致。

所以 8/16 位深转换和 full-scale 归一化不是跳变或错位来源。

### 2. 声道帧在 raw 立体声第 0 帧已经偏离

标准 IT 2.14+ stereo 是 split plane。诊断文件的 raw stereo 字节布局为：

```text
[L0 L1 ... L(N-1)] [R0 R1 ... R(N-1)]
```

但当前内部 reader 把它当作：

```text
[L0,R0,L1,R1,...]  (8-bit)
[L0_lo,L0_hi,R0_lo,R0_hi,...]  (16-bit)
```

固定控制矩阵中的第 0 帧证据：

| 用例 | 期望 `Matrix[0]` / `Matrix[1]` | 实际 `Matrix[0]` / `Matrix[1]` | 解释 |
|---|---|---|---|
| 8-bit raw stereo | `[-0.0703125, 0.0546875]`（L0=-9，R0=7） | `[-0.0703125, -0.0625]` | 第二通道读到 L1=-8 |
| 16-bit raw stereo | `[-0.28125, 0.21875]`（L0=-9216，R0=7168） | `[-0.28125, -0.25]` | 第二通道读到 L1=-8192 |

8-bit raw stereo 有 `32933/33000` 帧不匹配，16-bit raw stereo 有 `16966/17000` 帧不匹配；少量帧数值偶然接近，不影响布局错误结论。该偏离发生在 `pcm.Sample.Read()` 阶段，早于 pan mixer、插值和最终输出格式转换。

### 3. 播放速率在乐器转换阶段被立体声标志改写

速率链为：

```text
IMPS.C5Speed
  -> addSampleInfoToConvertedInstrument(): ii.SampleRate = C5Speed
  -> if stereo: ii.SampleRate /= 2
  -> voice.RenderAndTick():
       samplerAdd = LinearConverter.GetSamplerAdd(note60, inst.SampleRate, outputRate)
                  = frequencyMultiplier(=1) * inst.SampleRate / outputRate
```

`reports.json` 的 `rate_stage.checks` 记录了 8363 和 44100 两个输出采样率。固定控制画像结果：

| 声道 | 转换后 `inst.SampleRate` | 相对 8363 比率 | 音分偏差 | output=8363 的每输出帧步进 | output=44100 的步进 |
|---:|---:|---:|---:|---:|---:|
| mono | `8363.0` | `1.0` | `0` | `1.0` | `0.18965986` |
| stereo | `4181.5` | `0.5` | `-1200` | `0.5` | `0.09482993` |

因此立体声不是“轻微降速”，而是 C5 中心速率被直接减半；在相同输出采样率下，源样本遍历速度和音高都变为一半。该缺陷对 raw、IT214、IT215 立体声全部生效，包括尚未进入压缩解码器的 raw stereo。

首次机器渲染冒烟在 8363 Hz、2 输出通道下生成 `167` 个 tick 样本；所有未在加载期 panic 的用例都完成了一次 `Advance + Render`。这说明后续播放框架不会把速率恢复正确，也说明问题在进入渲染前已经固化在 instrument 元数据中。

### 4. IT214 块边界偏移可精确复算

固定宽度 IT214 mono 用例把压缩器的块内 delta 语义简化为可手算形式。标准编码在每个块开始时让 delta 积分器归零；第二块第一个编码值是该块第一个原始样本（因为块内第一次 `Deltafy` 的 `oldVal=0`）。

8 位用例：

- 第一块最后一帧 `n=32767`：`L(32767)=2`。
- 第二块起点 `n=32768`：`L(32768)=3`。
- 正确输出应为 `3/128 = 0.0234375`。
- 当前链把第二块第一个 delta 码 `3` 接到全局 `deltaDecode8` 的旧状态 `2` 上，得到 `2+3=5`，即 `5/128=0.0390625`。
- 边界窗口显示 `n=32768..32999` 全部恒定偏移 `2/128=0.015625`，恰好是第二块的 232 帧。

16 位用例同理：

- `n=16383`：`L16=-4096`。
- `n=16384`：`L16=-3072`，归一化 `-0.09375`。
- 当前全局积分得到 `-4096 + (-3072) = -7168`，归一化 `-0.21875`，误差 `0.125`。
- 第一处不匹配正是 `n=16384`；第二块共 616 帧，统计为 615 个 mismatch 帧，差异来自固定控制流尾部长度/padding 与最后少数帧，不影响边界根因。

自适应 OpenMPT 风格 IT214 8 位用例得到完全相同的边界统计（232 帧、首偏差 `n=32768`、误差 `0.015625`），说明该现象不是固定宽度编码器人为造成。

### 5. IT215 缺少第二次积分

IT215 载荷编码的是二次差分 `d2`。参考解码器每个块执行：

```text
mem1 += sign_extend(encoded_v)   // 恢复一次差分 d1
mem2 += mem1                    // 恢复原始 PCM x
output = mem2
```

当前链的 `uncompress*` 输出符号扩展后的编码值，然后只调用一次全局 `deltaDecode`。对 IT215 这只完成了第一次积分，而且没有块重置。

8 位 IT215 mono 的前两帧可直接验证：

- `n=0`：二次差分首值等于 `L8(0)=-9`；一次全局积分后仍为 `-9`，所以第 0 帧碰巧正确。
- `n=1`：`L8(1)=-8`，一次差分 `d1[1]=1`，块首 `d1[0]=-9`，所以二次差分 `d2[1]=1-(-9)=10`。
- 当前链从旧值 `-9` 再加 `10`，得到 `1`，即 `1/128=0.0078125`；期望值为 `-8/128=-0.0625`。
- 第一处 mismatch 正是 `n=1`，全部 31262 帧不匹配，最大误差 `0.078125`。

16 位 IT215 mono：

- `n=0` 的 `d2[0]=L16(0)=-9216`，第 0 帧碰巧正确。
- `d2[1]=10240`；当前一次积分得到 `-9216+10240=1024`，归一化 `0.03125`。
- 期望 `L16(1)=-8192`，归一化 `-0.25`；第一处 mismatch 为 `n=1`，最大误差 `0.3125`。

这解释了 IT215 不只是块边界跳变，而是整个波形导数值域错误。

### 6. 立体声压缩会耦合出错并可能 panic

标准立体声压缩流不是“交错压缩”，而是每个声道各自拥有一组块：先完整压缩左平面的所有块，再完整压缩右平面的所有块。参考解码器按 `channel` 外层循环、块内层循环，并在每个块重置积分器。

当前实现把 `si.Data` 当作一个单声道压缩字节流：

- `blklen` 取 `min(块样本上限, in.Len())`，不是块头 `clen` 指示的压缩 chunk 边界；
- 读取 `clen` 后没有用它限制或跳过当前 chunk；
- `itReadbits` 会从底层 `bytes.Reader` 继续读字节，可能进入下一块头或另一个声道平面；
- 宽度切换值可被误读成 `>9` 或 `>17`，直接 panic。

已记录的 panic 包括：

| 画像 | 用例 | panic | 位置 |
|---|---|---|---|
| fixed | `8bit-33000f-it214-2ch` | `Illegal bit width 205 for 8-bit sample` | `instrument.go:575` ← `instrument.go:426` |
| fixed | `16bit-17000f-it214-2ch` | `Illegal bit width 64 for 16-bit sample` | `instrument.go:685` ← `instrument.go:424` |
| reference | 四个立体声压缩用例 | width `244/129/25/193` | 同类 width 检查 |

`reports.json` 的 `panic` 字段保存完整 goroutine 栈。固定宽度 IT215 立体声未 panic 的用例也出现 `maxAbs=1.07031`（8 位）和 `1.27917`（16 位），边界窗口中出现约 `0.765625`、`-0.384888` 等明显不可能由题目小振幅向量产生的饱和/错位值。

还有一个解析边界需要在修复时一并考虑：`goaudiofile v1.0.16` 的 `it.Read` 对压缩样本仍按未压缩字节数 `Length * bytesPerSample * channels` 分配 `FullSample.Data`。紧凑自适应流短于该长度时，本诊断文件把载荷放在 EOF，尾部表现为零填充；固定宽度 16 位控制流因全 16 bit 定宽加块开销略大于原始 PCM（34010 vs 34000 字节，立体声 68020 vs 68000），`parser_prefix_matches_built_payload=false`，说明该分配/读取方式也可能截断非最优压缩流。它是压缩摄入链的次要脆弱点，但不是 raw stereo 错位或 mono IT214 边界偏移的原因。

## 独立原因与连锁现象划分

| 现象 | 直接观测阶段 | 根因分类 | 是否依赖其他缺陷 |
|---|---|---|---|
| 所有立体声降调/低八度 | `Instrument.SampleRate` 被 `/2`，随后 `GetSamplerAdd` 减半 | 独立 R1：速率元数据错误 | 否；raw stereo 也复现 |
| 立体声 L/R 错位 | `pcm.Sample.Read()` 的 Matrix 通道与分平面载荷不一致 | 独立 R2：IT stereoSplit 被按 interleaved 读取 | 否；raw stereo 第 0 帧复现 |
| IT214 块边界音色跳变 | 解压后全局 delta 积分跨过块重置点 | 独立 R3a：块/delta 状态错误 | 单声道即可复现 |
| IT215 全波形异常 | 只做一次全局积分，缺少第二次块内积分 | 独立 R3b：IT215 语义缺失 | 单声道、第 1 帧即可复现 |
| 立体声压缩 panic/严重乱码 | 块边界、声道平面、宽度状态同时错误 | R2 + R3 耦合 | 是交互放大；不是新的输入损坏 |
| 听感上的块跳变被放慢/变低 | 错误 PCM 已生成后，R1 又把立体声步进减半 | 连锁/叠加 | R1 改变播放时间尺度，但不改变 `Sample.Read` 数值 |
| 混音、声像、插值造成的变化 | 本次核心比较未经过这些阶段 | 已排除 | 无 effect/envelope/loop；native 归一化一致；全测试通过 |

## 修复边界（不实现）

建议把修复限制在 IT 样本导入与 PCM 布局适配边界，不要在 mixer、pan、插值或播放器中补偿。

1. **速率边界**：删除 [`format/it/load/instrument.go:495-497`](../format/it/load/instrument.go:495) 对 stereo 的 `/2.0`。`C5Speed` 是样本帧时钟；声道数只影响每帧字节数和混音矩阵，不改变中央音高采样率。

2. **声道布局边界**：在 IT 导入层识别 `TrackerVersion/TrackerCompatVersion >= 0x214` 且 sample stereo flag 置位的 `stereoSplit` 数据，二选一：
   - 解压/解码后把 `L plane + R plane` deplanarize 成内部现有 `pcm.SampleData` 期望的 `L,R,L,R...` 交错字节，再调用 `instrument.NewSample(..., numChannels=2, ...)`；或
   - 给 `voice/pcm.Sample` 增加 planar/stride 布局，使 `SampleData.readData` 对通道 `c` 从 `c*N*bps + n*bps` 寻址，而不是 `n*channels*bps + c*bps`。
  
   若选择 planar，循环、插值、`Seek/Tell` 和所有 `Sample.Read` 消费者都应按“帧”而非交错字节处理；现有 `Length` 已经是每声道帧数。

3. **压缩块边界**：重写或替换当前 `uncompress8IT214` / `uncompress16IT214` 的状态机，使其与 IT214/IT215 规范和 OpenMPT 参考实现一致：
   - 每个块先读 `u16 compressedSize`，把该 chunk 作为位读取边界；不要用 `in.Len()` 充当样本数，也不要跨 chunk 读取。
   - 8 位块最多 `0x8000` 样本，16 位块最多 `0x4000` 样本；立体声按左平面、右平面分别维护 `writtenSamples/writePos`。
   - 每块重置 width=9/17、bit reader 和积分器；正确实现 mode A/B/C 宽度切换与有符号扩展。
   - IT214 输出单次积分结果；IT215 输出双次积分结果。压缩路径不应再调用全局 `deltaDecode`。未压缩但 `ConvertFlags.IsSampleDelta()` 的普通 delta PCM 可保留现有全局 delta 解码。
   - 对非法 width、截断块和 EOF 返回可包装错误；加载器不应让合法文件触发 panic，也不应让一个坏块污染后续声道平面。

4. **解析依赖边界**：评估升级或包装 `github.com/gotracker/goaudiofile` 的 IT sample 读取，使压缩样本按块从 `SamplePointer` 读取，或暴露精确压缩流/块视图；避免用未压缩字节数分配并读取压缩 `Data`。若暂时不能改依赖，应在 playback 的 IT adapter 中基于原始文件/reader 自行解析压缩块。

5. **不要改动的下游边界**：`voice/render.go:42` 的 `GetSamplerAdd` 公式、`mixing/sampling` 插值、pan mixer 和输出重采样都是正确的消费侧；修复输入速率和布局后，它们应自然得到正确结果。

## 回归建议

建议把本诊断器的确定性向量提升为 `format/it/load` 的表驱动回归测试（或在 CI 中保留 `./diagnostics/run_audit.sh` 作为 characterization gate），至少断言：

- `8bit-33000f-raw-1ch` 与 `16bit-17000f-raw-1ch` 的全部内部 `Matrix` 值等于 `raw/128` 或 `raw*1024/32768`，误差为 0。
- raw stereo 转换后第 `n` 帧严格等于 `[L(n)/fullscale, R(n)/fullscale]`，而不是相邻左平面样本；覆盖 `n=0`、`n=32767/32768`、`n=16383/16384` 和末帧。
- 所有 stereo 用例转换后的 `Instrument.GetSampleRate()` 都等于 `8363`；note 60 linear period 下：
  - output `8363` 的 `GetSamplerAdd == 1`；
  - output `44100` 的 `GetSamplerAdd == 8363/44100`。
- IT214 mono 在 `32768`（8 位）和 `16384`（16 位）块边界后不再出现固定旧预测偏移；第二块首帧等于块内重置后的 `L(boundary)`。
- IT215 mono 第 1 帧即恢复原始二次积分结果，而不是一次差分；断言 `n=0..20` 的精确值或全量 SHA-256。
- IT214/IT215 stereo 能完成加载且 `Sample.Read()` 的 L/R 分别匹配两个平面；不得 panic。
- 增加块边界邻域属性测试：长度 `32767/32768/32769`、`16383/16384/16385`，以及双块 + 立体声平面顺序组合。
- 增加损坏/截断块测试，要求返回 error 而不是 panic；保留当前 panic 栈作为修复前 characterization。
- CI 可选用系统 libopenmpt 运行 [`verify_reference.py`](./verify_reference.py)，把“自研编码器生成的文件被参考解码器接受且与 raw 等价”作为输入构造正确性门禁。

修复前，这些新断言应在当前基线失败；修复后重新运行 `./diagnostics/run_audit.sh`，`summary.csv` 中除已知故意构造的坏输入测试外应无 mismatch、无 panic，立体声速率比率应为 `1`。当前仓库既有 `go test ./...` 全绿（日志见 [`out/full-tests.log`](./out/full-tests.log)），说明缺少的正是上述 IT 立体声/压缩向量覆盖。

## 本次验证命令结果摘要

- `./diagnostics/run_audit.sh`：退出码 `0`；两个画像各 12 个用例均生成报告，libopenmpt 两组各 8 项压缩/raw 等价检查全部通过，相关 IT/PCM/instrument/feature 测试通过。
- `go test ./...`：退出码 `0`，所有包通过。
- 生产工作区未被修改；新增内容均在未跟踪的 `diagnostics/` 目录中。
