# IT 换键续奏与 J37 琶音错音诊断、分层根因和兼容修复设计

## 结论

问题不是样本数据、音量链、包络、滤波或循环读取造成的。给定的原生 `song.Song` 可以精确复现三类状态错误：

1. **省略乐器号的新音丢失了 1 号乐器的解析上下文**：共享解码路径把 IT 的 `SampleID.GetIndexAndSample()` 返回的 0-based 索引当成 `song.Data.GetInstrument()` 需要的 1-based 乐器 ID，并且没有把重新解析出的样本乐器写回 `NewNoteInfo.Inst`。结果 `(60, 省略乐器)` 续奏仍使用样本 0 的 `+0.25` 和基音 60，而不是显式 `(60,1)` 应选的样本 1 `-0.5`、映射音高 72。
2. **琶音基准使用了原始键盘键，而不是键盘映射后的基音**：J37 应相对 `60 → 样本1 / 音高72` 的映射基音循环 `72 / 75 / 79`；当前代码从 `channel.prev.Semitone` 取得原始键 60，实际请求变成 `60 / 63 / 67`。
3. **琶音周期被绝对覆盖且没有行末恢复，同时 IT voice 的缓存 `finalPeriod` 使周期生效滞后一拍**：J37 的最后一个偏移会泄漏到后续空行或“仅乐器 1”行；相位增量反推出的实际重采样半音依次出现 `72 → 60 → 63 → 67` 的错位序列。

诊断器在当前工作区基线上得到 **31 项 oracle mismatch**：

| 场景 | 结果 | 主要失败 |
|---|---:|---|
| `explicit_pair`：`(48,1) → (60,1)` | PASS | 显式映射和第三样本映射的正常路径正确 |
| `omitted_instrument_then_inst_only` | 11 | 6 次 PCM 选样错误，5 个可推断 tick 的相位/音高错误 |
| `arp_j37_then_empty` | 10 | J37 基准错误、周期生效滞后、琶音尾音泄漏 |
| `arp_j37_then_instrument_only` | 10 | 选样恰好正确，但仍继承错误琶音周期 |
| `third_sample_mapping`：`(48,1) → (72,1)` | PASS | 样本 2 `+0.75`、映射音高 48、半速相位正确 |

`go test ./...` 在加入诊断包后仍全部通过；诊断包本身是 `package main`，不改变生产代码。

## 复现方式

```bash
cd /workspace
go run ./diagnostics/itkeyarp
go run ./diagnostics/itkeyarp --strict   # 基线有 mismatch 时退出码为 1
go test ./...
```

关键产物：

- 结构化证据：[report.json](/workspace/diagnostics/itkeyarp/out/report.json)
- 逐 tick 轨迹：[omitted trace](/workspace/diagnostics/itkeyarp/out/omitted_instrument_then_inst_only.trace.txt)、[arp empty trace](/workspace/diagnostics/itkeyarp/out/arp_j37_then_empty.trace.txt)、[arp instrument-only trace](/workspace/diagnostics/itkeyarp/out/arp_j37_then_instrument_only.trace.txt)
- PCM 物证：[out 目录](/workspace/diagnostics/itkeyarp/out) 下的五个 1 kHz 单声道 WAV
- 基线命令输出：[current-strict.stdout.txt](/workspace/diagnostics/itkeyarp/current-strict.stdout.txt)
- 全量测试日志：[workspace-full-test.txt](/workspace/diagnostics/itkeyarp/workspace-full-test.txt)

## 诊断夹具

诊断器直接构造已转换的原生 IT `layout.Song[period.Linear]`，没有生成或解析 `.it` 文件。

三个样本均为 8 帧、单声道、native float PCM，每帧常量值分别为：

| 样本槽 | 常量 PCM | 8 帧正向循环 | 源采样率 |
|---:|---:|---|---:|
| `Instruments[0]` | `+0.25` | `loop.Normal{Begin:0, End:8}` | 8363 Hz |
| `Instruments[1]` | `-0.50` | `loop.Normal{Begin:0, End:8}` | 8363 Hz |
| `Instruments[2]` | `+0.75` | `loop.Normal{Begin:0, End:8}` | 8363 Hz |

1 号乐器的 `InstrumentNoteMap[1]` 按题目设置为：

| 原始键盘键 | 解析到的 `Song.Instruments` 下标 | 返回的映射音高 | 可听常量 |
|---:|---:|---:|---:|
| 48 | 0 | 60 | `+0.25` |
| 60 | 1 | 72 | `-0.50` |
| 72 | 2 | 48 | `+0.75` |

所有音量节点都设到满值：全局/混音 `FineVolume(0x80)`、通道初值 `Volume(0x40)`、乐器默认音量 `Volume(0x40)`、采样混音音量 `FineVolume(0x80)`。没有音量包络、淡出、滤波器、颤音或自动 vibrato 启用。

歌曲参数为 `InitialBPM=125`、`InitialTempo=3`（这里的 `InitialTempo` 是每行 tick 数，即 speed），输出 sampler 为 1000 Hz、单声道。库的 tick 时长公式是 `2500ms / BPM`，所以每个 tick 为 `20ms`，在 1 kHz 输出下正好是 **20 个输出样本**；每行 3 tick，即每行 60 个输出样本、60 ms。

诊断矩阵包含五个三行模式，每个模式固定驱动 9 个 tick：

1. `explicit_pair`：`(48,1)`、`(60,1)`、空行。
2. `omitted_instrument_then_inst_only`：`(48,1)`、只有 note 60 无乐器号、只有乐器 1。
3. `arp_j37_then_empty`：`(48,1)`、`(60,1) J37`、空行。
4. `arp_j37_then_instrument_only`：`(48,1)`、`(60,1) J37`、只有乐器 1。
5. `third_sample_mapping`：`(48,1)`、`(72,1)`、空行。

## 选样、周期和实际 PCM 的因果链

### 1. 行数据如何进入乐器和周期

每行先由 [machine.go](/workspace/player/machine/machine.go:243) 的 `updateInstructions` 调用 `channel.decodeNote`。IT 行数据是 [channel.Data](/workspace/format/it/channel/data.go:39)，其中 `Note=48/60/72` 直接被 [FromItNote](/workspace/format/it/note/note.go:17) 转成 0-based `note.Normal`。

显式乐器列调用 [layout.Song.GetInstrument](/workspace/format/it/layout/song.go:49)。它的实际契约是 **1-based 乐器 ID**：

```go
if instID == 0 { return nil, st }
idx := instID - 1
if rm := inm[st]; rm != 0 {
    idx, st = rm.Split() // 高 8 位是 Instruments 下标，低 8 位是映射音高
}
return s.Instruments[idx], st
```

因此 `(48,1)` 的链路是：

```text
Data.Instrument=1, Note=48
  -> GetInstrument(1, 48)
  -> noteMap[48] = NewSemitoneSample(0, 60)
  -> Instruments[0]（常量 +0.25 的 8 帧样本）
  -> 返回 resolved semitone=60
  -> ConvertToPeriod(Normal(60))
  -> Linear{ Finetune: 60*64 = 3840 }
```

`(60,1)` 同理解析到 `Instruments[1]` 和音高 72；`(72,1)` 解析到 `Instruments[2]` 和音高 48。诊断输出的 PCM 均值分别精确为 `+0.25`、`-0.5`、`+0.75`，证明选样链正确。

### 2. 周期如何变成采样前进量

IT Linear 系统的基准是音高 60（C-5）对应 8363 Hz：[system.go](/workspace/format/it/system/system.go:10) 和 [system.go](/workspace/format/it/system/system.go:24) 定义 `DefaultC5SampleRate=8363`、每半音 64 个 finetune、每八度 768。[LinearConverter.GetFrequency](/workspace/period/linearconverter.go:28) 计算：

```text
ratio(st) = 2^((st - 60) / 12)
samplerAdd = ratio(st) * 8363 / 1000
```

每个 tick 渲染 20 个输出样本，所以一个 tick 内源采样位置的理论前进量为：

```text
Δphase(st) = 20 * 8363 / 1000 * 2^((st-60)/12)
           = 167.26 * 2^((st-60)/12) 源帧
```

本题关键值是：

| 语义音高 | 倍率 | 每输出样本前进 | 每 tick 相位前进 |
|---:|---:|---:|---:|
| 48 | 0.5 | 4.1815 | 83.63 |
| 60 | 1.0 | 8.3630 | 167.26 |
| 72 | 2.0 | 16.7260 | 334.52 |
| 75（J37 正确的 +3） | 2^1.25 ≈ 2.3784 | 19.889 | 397.82 |
| 79（J37 正确的 +7） | 2^(19/12) ≈ 2.9966 | 25.061 | 501.21 |

[voice.RenderAndTick](/workspace/voice/render.go:33) 取 `GetFinalPeriod()`，用上面的 `samplerAdd` 创建采样器；[component.Sampler.GetSample](/workspace/voice/component/sampler.go:101) 按小数位置做相邻帧插值，并通过 [loop.Normal.CalcPos](/workspace/voice/loop/normal.go:19) 在 `[0,8)` 内回绕。由于三个样本的 8 帧全部是同一常量，插值不会改变幅度；因此 PCM 幅度是“选了哪个样本”的直接证据，而 tracer 中的位置增量可以反推“实际使用了什么周期”。

诊断器用相邻 tick Dump 的起始位置计算：

```text
observedSt = 60 + 12 * log2(ΔobservedPhase / 167.26)
```

反推结果四舍五入后与整数半音完全一致，说明相位、循环和重采样数学本身是完整的；错音来自上游状态选择，而不是 PCM 读取越界。

### 3. “末相位完整”的观测含义

第三样本 `(72,1)` 的当前基线轨迹就是完整相位链的正向证据：

```text
call03 start=0.00      PCM=+0.75 actualSt=48 Δ=83.63
call04 start=83.63     PCM=+0.75 actualSt=48 Δ=83.63
call05 start=167.26    PCM=+0.75 actualSt=48 Δ=83.63
call06 start=250.89    PCM=+0.75 actualSt=48 Δ=83.63
call07 start=334.52    PCM=+0.75 actualSt=48 Δ=83.63
call08 start=418.15    PCM=+0.75
```

位置持续增长并由 8 帧 Normal loop 取模，没有在样本末端读取垃圾数据。修正后的琶音场景也保持同样的连续性：J 行相位按 `334.52 → 397.82 → 501.21` 推进，下一行恢复基音 72 后每 tick 回到 `334.52`。

## 当前基线的关键证据

### 显式对照路径正确

`explicit_pair` 的关键调用为：

```text
call03 r1 t0 PCM=-0.500000 sample=1 actualSt=72 Δ=334.5 start=0.00
call04 r1 t1 PCM=-0.500000 sample=1 actualSt=72 Δ=334.5 start=334.52
call05 r1 t2 PCM=-0.500000 sample=1 actualSt=72 Δ=334.5 start=669.04
call06 r2 t0 PCM=-0.500000 sample=1 actualSt=72 Δ=334.5 start=1003.56
```

这说明显式乐器号、键位映射、样本对象切换、重触发清相位和映射基音周期在当前代码中可以正常工作。

### 省略乐器号续奏错误

`omitted_instrument_then_inst_only` 的实际输出是：

```text
call03 r1 t0 PCM=+0.250000 sample=0 actualSt=60 Δ=167.3 start=0.00
call04 r1 t1 PCM=+0.250000 sample=0 actualSt=60 Δ=167.3 start=167.26
call05 r1 t2 PCM=+0.250000 sample=0 actualSt=60 Δ=167.3 start=334.52
call06 r2 t0 PCM=+0.250000 sample=0 actualSt=60 Δ=167.3 start=501.78
call07 r2 t1 PCM=+0.250000 sample=0 actualSt=60 Δ=167.3 start=669.04
```

期望应与显式 `(60,1)` 相同：`-0.5`、样本 1、半音 72、每 tick `334.52` 源帧。

代码断点在 [channel_notedecode.go:58](/workspace/player/machine/channel_notedecode.go:58)：

```go
} else if st != 0 && c.target.Inst != nil {
    i, _ := c.target.Inst.GetID().GetIndexAndSample()
    ii, st = m.songData.GetInstrument(i, st)
    inst, _ = ii.(*instrument.Instrument[...] )
    // 注意：这里没有 changeNote.Inst.Set(inst)
}
```

对 IT 映射后的样本对象，其 ID 是 [SampleID](/workspace/format/it/channel/sampleid.go:8)：

```go
SampleID{InstID: 1, SampID: 0/1/2}
GetIndexAndSample() 返回 (InstID-1, SampID) = (0, 0/1/2)
```

于是省略乐器分支用 `i=0` 调用 [GetInstrument](/workspace/format/it/layout/song.go:50)，立即命中 `instID == 0` 并返回 `nil`。即使将来某个 ID 实现返回 1-based，这个分支也没有执行 `changeNote.Inst.Set(inst)`，`channel.RowStart` 不会把新解析出的样本乐器设为 `c.target.Inst`；下一次重触发的 `doSetupInstrument` 仍看到旧的样本 0。

第三行“仅乐器 1”又走 [channel_notedecode.go:52](/workspace/player/machine/channel_notedecode.go:52)：

```go
ii, st = m.songData.GetInstrument(i, c.prev.Semitone.Coalesce(st))
```

`c.prev.Semitone` 并不是“映射后的基音”，只是一个 `memory.Value`。显式 `(48,1)` 调用 `Coalesce(48)` 后它保存原始键 48；省略乐器的 `(60,...)` 分支根本没有更新它。因此第三行 instrument-only 用 `Coalesce(0)` 取回 48，再次解析到样本 0/音高 60。

### J37 琶音基准和尾音错误

J37 的高 nibble 是 3、低 nibble 是 7。IT 的 [doArpeggio](/workspace/format/it/channel/machine.go:40) 按 `tick % 3` 选择 `0 / x / y`：

```text
tick0: delta 0
tick1: delta +3
tick2: delta +7
```

但共享的 [DoChannelArpeggio](/workspace/player/machine/machine_channel.go:398) 使用：

```go
st := c.prev.Semitone.Coalesce(0)
tp := m.ConvertToPeriod(note.Normal(note.Semitone(int8(st) + delta)))
freqMod.SetPeriod(tp)
```

在 `(60,1) J37` 行，解码阶段虽然通过映射得到了 `resolvedST=72` 并把播放周期设为 C-6，但 `c.prev.Semitone` 仍保存原始键入值 60。因此效果请求的绝对半音是：

| call | tick | 请求半音（当前） | 正确映射基音后的半音 | 诊断捕获的请求值 |
|---:|---:|---:|---:|---:|
| 03 | 0 | 60 | 72 | 60 |
| 04 | 1 | 63 | 75 | 63 |
| 05 | 2 | 67 | 79 | 67 |

更关键的是实际进入混音器的周期还有一拍缓存滞后。IT voice 的 [GetFinalPeriod](/workspace/format/it/voice/modulator_freq.go:28) 返回缓存的 `v.finalPeriod`；而效果路径调用的 [itVoice.SetPeriod](/workspace/format/it/voice/modulator_freq.go:9) 只更新内部 `FreqModulator`，没有调用 `itVoice.updateFinal()`。缓存通常在 [itVoice.Tick](/workspace/format/it/voice/voice.go:293) 渲染结束后的 deferred tick 中刷新。[voice.RenderAndTick](/workspace/voice/render.go:33) 在渲染前读取缓存，所以本 tick 效果写入的新周期可能要到下一缓冲才被采样器使用。

相位反推得到的当前实际序列为：

| call | 逻辑 tick | 请求值 | 相位反推实际值 | 期望理想值 | 说明 |
|---:|---:|---:|---:|---:|---|
| 03 | J t0 | 60 | 72 | 72 | 重触发 Reset 刷新了行基音缓存，暂时掩盖 tick0 的错误请求 |
| 04 | J t1 | 63 | 60 | 75 | 实际仍用上一缓冲结束时缓存的 J tick0 周期 |
| 05 | J t2 | 67 | 63 | 79 | 实际使用 J tick1 的周期 |
| 06 | 空行/仅乐器行 t0 | 无新效果 | 67 | 72 | J tick2 的绝对周期已覆盖基音并残留 |
| 07 | 后续 t1 | 无 | 67 | 72 | 没有行级恢复，错误尾音持续 |

在 `arp_j37_then_instrument_only` 中，第三行只有乐器号、没有音符。当前解码会执行：

```go
changeNote.Period.Set(c.prev.Period)
changeNote.Inst.Set(inst)
```

而 J 行 `RowEnd` 保存的 `c.prev.Period` 是最后一次 `SetPeriod(67)` 后的周期；于是 instrument-only 行把这个琶音尾周期继续设到 voice。它没有设置 `ActionTick` 或 `Pos`，所以不会自动重触发；这正是需要保留的既有纯乐器列语义。修复应纠正它用来解析最近按键和恢复基音的状态，而不是把 instrument-only 改成强制 key-on。

## 分层根因

### 第一层：歌曲 ID 与键位映射契约不一致

- [layout.Song.GetInstrument](/workspace/format/it/layout/song.go:49) 的实现要求 1-based 乐器 ID；注释却写“0-based”，容易误导调用方。
- 行内 `Data.GetInstrument()` 返回文件中的原始 IT 乐器号，因此显式列正确。
- 续奏分支从 `instrument.ID.GetIndexAndSample()` 反推 ID；IT/XM 的 `SampleID` 第一个返回值是 `InstID-1`，S3M 的 `InstID.GetIndexAndSample()` 也返回 0-based 索引。共享机器层不能假设这个返回值等于 `song.Data.GetInstrument` 的 ID 参数。
- 省略乐器分支还遗漏 `changeNote.Inst.Set(inst)`，使解析结果只存在于局部变量。

### 第二层：“原始按键”和“映射后基音”共用一个状态

当前 `channel.prev.Semitone` 名义上是上一半音，实际只在显式乐器分支通过 `memory.Value.Coalesce` 保存传入的原始 note。它没有保存 `GetInstrument` 返回的 remapped semitone，也没有在省略乐器分支更新。

这导致两个不同用途被混在一起：

- **原始键盘键**：供后续“仅乐器列”在同一乐器的 `InstrumentNoteMap` 中查样本，例如最近键是 60。
- **映射后 sounding base**：供琶音偏移和最终周期使用，例如键 60 映射到音高 72。

题目中的极端映射 `72 → 样本2 / 音高48` 尤其能区分二者：如果把映射后的 48 再当作键盘键查 map，就会错误回到样本 0/音高60。

### 第三层：琶音是行内瞬时效果，但实现成永久绝对周期覆盖

Jxy 的三个 tick 应围绕当前音符的映射基音循环；行结束后，没有 J 指令的行应回到基音。当前 `DoChannelArpeggio` 直接把“base+delta”转成绝对 `Period` 并 `SetPeriod`，覆盖 `FreqModulator.unkeyed.period`。代码没有：

- 保存该行的映射基音；
- 在 J 行结束或下一行第一个 tick 恢复基音；
- 把琶音建模为相对 delta；
- 避免把最后一个琶音周期写入 `prev.Period` 供 instrument-only 行继承。

### 第四层：IT voice 周期缓存的生效时序

机器效果在 `Advance()` 中写入频率组件，随后 `Render()` 才调用 `voice.RenderAndTick`。IT voice 的 `GetFinalPeriod()` 返回缓存字段，而 `SetPeriod/SetPeriodDelta` 不刷新该缓存；缓存要等渲染后的 deferred `itVoice.Tick()` → `updateFinal()` 才更新。结果是当前 tick 的 pitch 效果可能在下一音频缓冲才生效。

这不是题目常量 PCM 幅度错误的唯一原因，但它解释了为什么诊断中的“请求半音”和“相位反推实际半音”错开一拍，也会在真实音调样本上造成明显的琶音延迟、滑音和尾音错误。

### 第五层：sequencer 行边界与渲染顺序的放大效应

`runTick` 在一个 `Advance()` 内处理当前 tick、到达 `tempo` 后执行 `onRowEnd`、切换下一行并执行下一行 `onRowStart`；之后调用方再 `Render()`。因此一行第三个 tick 的渲染可能已经看到下一行 `RowStart` 暂存的状态。诊断器按调用序号和 `ticksPerRow=3` 标注逻辑行/tick，并用 tracer 的渲染前位置交叉验证。

这个顺序问题不改变本报告的选样根因，但修复设计应避免把“下一行恢复”放在同一 `Advance` 的 `RowEnd/RowStart` 中过早生效；实验验证采用“在下一行第一个 tick 的效果执行前恢复”，与当前驱动顺序兼容。

## 兼容修复设计

本任务不要求交付生产补丁；以下设计已在 `/tmp` 的仓库副本中做过等价实现验证。临时副本只修改生产代码，未改动 `/workspace`；验证输出见 [fix-design-validation.stdout.txt](/workspace/diagnostics/itkeyarp/fix-design-validation.stdout.txt)，全量测试见 [fix-design-full-test.txt](/workspace/diagnostics/itkeyarp/fix-design-full-test.txt)。实验结果是五个诊断场景全部 `total_findings: 0`，且临时副本 `go test ./...` 全部通过。

### 1. 显式区分三个通道状态

在 `player/machine/channel.go` 的 `prev` 状态中增加或在逻辑上拆分：

```go
LastInstrumentID int          // 最近一个行内出现的 1-based 乐器 ID，例如 1
LastKey          note.Semitone // 最近原始键盘键，例如 60
ResolvedBase     note.Semitone // GetInstrument 返回的映射音高，例如 72
ArpRestorePending bool         // 上一行是否运行过 J 琶音
```

保留现有 `prev.Semitone` 字段和 `memory.Value` API，以避免破坏其他格式和外部 tracer；新逻辑不再把它当作映射后的琶音基准。

### 2. 修正 `decodeNote` 的三个分支

推荐改 [channel_notedecode.go](/workspace/player/machine/channel_notedecode.go)：

- **显式乐器 + 正常音符**：
  - `instID := d.GetInstrument()`，并记录 `LastInstrumentID`。
  - 用当前 `st`（原始键）调用 `GetInstrument(instID, st)`。
  - 保存 `LastKey = 原始键`。
  - 用返回的 `resolved` 覆盖后续播放 semitone，并保存 `ResolvedBase = resolved`。
  - 保持现有 `ActionRetrigger`、`Pos{}`、乐器默认音量/NNA 行为。
- **有正常音符但省略乐器号**：
  - 使用 `c.prev.LastInstrumentID`，不要调用 `target.Inst.GetID().GetIndexAndSample()` 反推格式相关索引。
  - 调用 `GetInstrument(lastInstrumentID, currentKey)`。
  - 必须执行 `changeNote.Inst.Set(inst)`，使 `channel.RowStart` 更新 `c.target.Inst`，随后 `DoNoteAction` 的 `doSetupInstrument` 才能在样本对象变化时调用 `cv.Setup(inst)`。
  - 更新 `LastKey` 和 `ResolvedBase`。
- **只有乐器号、没有音符**：
  - 用 `LastKey` 作为 `GetInstrument(lastInstrumentID, LastKey)` 的键，因此题目中的 instrument-only 行会用最近键 60 找到样本 1/映射音高 72。
  - 不新增 `ActionTick`、不设置 `Pos`、不强制 retrigger；继续走当前 `ActionContinue`/voice 续奏语义。
  - 只更新目标乐器和周期基线状态。若乐器对象变化，仍由下一次真实音符触发时的 `doSetupInstrument` 安装；这保持既有纯乐器列语义。

对于没有键盘映射的 S3M/XM/通用 `BaseSong`，`GetInstrument` 通常原样返回传入 semitone；新字段会退化为旧行为，风险可控。共享机器代码不应直接 import IT 包来做类型断言；保留 `song.Data.GetInstrument` 的 ID 契约并由调用方保存原始 ID 是最兼容的边界。

同时建议把 [layout.Song.GetInstrument](/workspace/format/it/layout/song.go:48) 和 `song.Data.GetInstrument` 的注释明确为“1-based format instrument ID；返回的第二个值是解析后的播放半音”，避免后续再次把 `GetIndexAndSample()` 的 0-based 结果传入。

### 3. 把琶音改成基于 `ResolvedBase` 的行内调制

修改 [DoChannelArpeggio](/workspace/player/machine/machine_channel.go:398)：

```go
base := c.prev.ResolvedBase
if base == 0 {
    base = c.prev.Semitone.Coalesce(0) // 旧数据/旧调用方回退
}
target := note.Normal(note.Semitone(int8(base) + delta))
tp := m.ConvertToPeriod(target)
freqMod.SetPeriod(tp)
c.arpRestorePending = true
```

更长期的干净实现是让琶音通过 `SetChannelPeriodDelta` 表达半音偏移，并由频率转换器按当前 system 的每半音 finetune 数换算；但当前 `DoChannelArpeggio` 是 IT/S3M/XM 共享的绝对 semitone 路径，继续使用 `ConvertToPeriod(base+delta)` 改动最小。

恢复时机采用实验验证过的方案：在 [channel.Tick](/workspace/player/machine/channel_tick.go:20) 开头，仅当 `m.ticker.current.Tick == 0 && c.arpRestorePending` 时，用 `ResolvedBase` 重新 `ConvertToPeriod` 并 `SetPeriod`，然后清除标记，再执行当前行指令。这样：

- J 行自身的 tick0/tick1/tick2 不受恢复干扰；
- J 行第三个 tick 仍使用 `+7`；
- 下一行第一个 tick 的音频使用恢复后的映射基音；
- 空行和 instrument-only 行都不会继承最后一个琶音周期；
- 不改变 instrument-only 行的触发模型。

如果后续重构 sequencer 渲染顺序，更理想的是在最终 tick 渲染完成后再执行 row end/next row start；但上述 pending-restore 不需要重排公共 API 或调用方循环。

### 4. 让 IT 周期写入立即生效

在 [format/it/voice/modulator_freq.go](/workspace/format/it/voice/modulator_freq.go:9) 中，让 setter 同步刷新 voice 缓存：

```go
func (v *itVoice[TPeriod]) SetPeriod(period TPeriod) error {
    if period.IsInvalid() { return nil }
    if err := v.freq.SetPeriod(period); err != nil { return err }
    return v.updateFinal()
}

func (v *itVoice[TPeriod]) SetPeriodDelta(delta period.Delta) error {
    if err := v.freq.SetPeriodDelta(delta); err != nil { return err }
    return v.updateFinal()
}
```

`updateFinal` 已经会组合频率组件、音高包络和最终周期；实验副本中该改动与状态修复一起通过了全部现有测试。另一种更小的接口方案是让 `itVoice.GetFinalPeriod()` 直接返回当前频率组件结果并叠加 pitch envelope，但会把 envelope 组合逻辑从缓存路径挪到渲染路径；推荐先采用 setter 刷新。

### 5. 回归验证建议

把本诊断中的五个原生 Song 场景沉淀为 `player/machine` 或 `format/it` 的表驱动测试，断言应直接检查：

- 每个 tick 的 mono PCM 均值等于三个常量之一；
- 从采样位置增量反推的半音等于 oracle；
- 省略乐器行与显式乐器行的 PCM/相位序列完全一致；
- instrument-only 行不产生新的 `ActionTick`/位置重置，但使用最近键映射；
- J37 的请求/实际半音序列为 `[72,72,75,79]` 的行内分布，下一行恢复 72；
- `(48,1) → (72,1)` 选择样本 2 且相位增量为 83.63/tick。

还应补一个非恒值 8 帧样本测试，检查循环边界插值和末相位；当前常量夹具用于隔离选样和周期，非恒值测试用于覆盖真实音色和 interpolation。

## 修复设计的实验验证

我在 `/tmp/it-fix-experiment-1` 复制了当前仓库，并仅在该临时副本中应用上述核心修法：保留原始乐器 ID、区分 `LastKey/ResolvedBase`、修正省略乐器分支的 `Inst` 写回、琶音使用映射基音并在下一行 tick0 恢复、IT period setter 立即刷新 `finalPeriod`。

结果：

- 临时副本 `go test ./...`：通过，日志见 [fix-design-full-test.txt](/workspace/diagnostics/itkeyarp/fix-design-full-test.txt)。
- 同一份五场景诊断器在修复副本运行：五个场景全部 `PASS`，`Total oracle findings: 0`，输出见 [fix-design-validation.stdout.txt](/workspace/diagnostics/itkeyarp/fix-design-validation.stdout.txt)。
- `/workspace` 中的生产代码未被修改；本交付只新增 `diagnostics/itkeyarp/` 诊断包和证据文件。

## 最终判断

“省略列续奏应与显式乐器同声”的直接修复点是保留并复用行内 1-based 乐器 ID、把重新映射出的样本乐器写回通道；“纯乐器列沿用最近按键”需要独立保存原始键盘键；“琶音基于映射音高且结束恢复基音”需要使用 `GetInstrument` 返回的 resolved semitone 并增加行级恢复；“末相位完整”由现有 8 帧正向循环和位置回绕保证，诊断中的相位增量已验证其数学链。IT voice 的周期缓存刷新是让效果在当前 tick 真正进入 PCM 重采样的必要配套修正。
