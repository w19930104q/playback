# IT 换键续奏 / J37 琶音诊断

这个目录是可独立运行的诊断包，不修改 `player` 或 `format/it` 生产代码。

运行：

```bash
cd /workspace
go run ./diagnostics/itkeyarp

# 基线存在已知错音时，诊断器返回非零状态，适合脚本/CI 复现
go run ./diagnostics/itkeyarp --strict
```

输出默认写入 `diagnostics/itkeyarp/out/`：

- `report.json`：每个 tick 的 PCM 统计、样本选择、采样相位、请求半音、反推实际半音和全部 finding。
- `<scenario>.trace.txt`：逐 tick 人类可读轨迹。
- `<scenario>.wav`：捕获到的 1 kHz 单声道 16-bit PCM 物证。

完整根因和兼容修复设计见 [DIAGNOSIS.md](/workspace/diagnostics/itkeyarp/DIAGNOSIS.md)。

当前仓库基线的 `--strict` 结果保存在 [current-strict.stdout.txt](/workspace/diagnostics/itkeyarp/current-strict.stdout.txt)，共有 31 项 oracle mismatch。仓库全量测试日志见 [workspace-full-test.txt](/workspace/diagnostics/itkeyarp/workspace-full-test.txt)。

我还在 `/tmp` 的仓库副本中验证了报告里的兼容修法方向；验证输出复制在 [fix-design-validation.stdout.txt](/workspace/diagnostics/itkeyarp/fix-design-validation.stdout.txt)，该临时副本的全量测试日志在 [fix-design-full-test.txt](/workspace/diagnostics/itkeyarp/fix-design-full-test.txt)。
