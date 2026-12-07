| Case | Payload bytes | Parsed data bytes | Prefix | Internal rate | Ratio | Max err | Mismatch frames | First issue |
|---|---:|---:|:---:|---:|---:|---:|---:|---|
| `8bit-33000f-raw-1ch` | 33000 | 33000 | True | 8363 | 1 | 0 | 0 | OK |
| `8bit-33000f-raw-2ch` | 66000 | 66000 | True | 4181.5 | 0.5 | 0.125 | 32933 | n=0 want=[-0.0703125, 0.0546875] got=[-0.0703125, -0.0625] |
| `8bit-33000f-it214-1ch` | 12165 | 33000 | True | 8363 | 1 | 0.015625 | 232 | n=32768 want=[0.0234375] got=[0.0390625] |
| `8bit-33000f-it214-2ch` | — | — | — | — | — | 0 | — | PANIC: Illegal bit width 244 for 8-bit sample |
| `8bit-33000f-it215-1ch` | 9126 | 33000 | True | 8363 | 1 | 0.078125 | 31262 | n=1 want=[-0.0625] got=[0.0078125] |
| `8bit-33000f-it215-2ch` | — | — | — | — | — | 0 | — | PANIC: Illegal bit width 129 for 8-bit sample |
| `16bit-17000f-raw-1ch` | 34000 | 34000 | True | 8363 | 1 | 0 | 0 | OK |
| `16bit-17000f-raw-2ch` | 68000 | 68000 | True | 4181.5 | 0.5 | 0.5 | 16966 | n=0 want=[-0.28125, 0.21875] got=[-0.28125, -0.25] |
| `16bit-17000f-it214-1ch` | 29089 | 34000 | True | 8363 | 1 | 1.125 | 17000 | n=0 want=[-0.28125] got=[0.71875] |
| `16bit-17000f-it214-2ch` | — | — | — | — | — | 0 | — | PANIC: Illegal bit width 25 for 16-bit sample |
| `16bit-17000f-it215-1ch` | 7844 | 34000 | True | 8363 | 1 | 1.25 | 17000 | n=0 want=[-0.28125] got=[0.71875] |
| `16bit-17000f-it215-2ch` | — | — | — | — | — | 0 | — | PANIC: Illegal bit width 193 for 16-bit sample |
