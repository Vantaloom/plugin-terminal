# 终端

Vantaloom 的终端插件：在左栏和右侧标签页里开终端，可以分屏。关掉窗口、更新插件或更新 Vantaloom 时终端继续运行。智能体用它运行命令，也能操作分给它的终端。

## 目录

| 位置 | 内容 |
| --- | --- |
| `main.go` | 同一个程序的两个角色：插件本身，和终端所在的守护进程（`daemon <数据目录>`） |
| `service/` | 插件：连接守护进程、智能体的命令与终端工具、正在运行的进程清单 |
| `daemon/` | 守护进程：伪终端、屏幕缓冲、输出流 |
| `ui/sessions` | 界面服务 `terminalSessions` 和设置页 |
| `ui/tab` | 右侧的终端标签、命令标签 |
| `ui/station` | 左栏的「终端」：列表、整块终端和分屏 |

守护进程从数据目录里的一份副本运行（`pty/program/<构建>/`），所以更新和卸载插件不会被正在运行的终端挡住。

## 开发

把本仓库放在 `Vantaloom-plugin-repos/plugin-terminal`，主仓放在旁边的 `Vantaloom-ui`。

```bash
node ../../Vantaloom-ui/scripts/external-plugins.mjs setup   # 准备界面 SDK 和依赖，构建界面
go test ./...
node --import file:///<主仓>/sdk/web/test.mjs --test "ui/**/*.test.ts"
```

插件规范见主仓的 `sdk/SKILL.md`。

## 许可

[GPL-3.0](LICENSE)
