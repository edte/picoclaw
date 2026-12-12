package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const HelpToolName = "help"

// HelpTool serves on-demand operational manuals so seldom-used instructions
// (router self-management, Mijia advanced usage, cron scheduling, memory policy)
// don't bloat every casual voice or chat turn's system prompt (inspired by
// HCHogan/max's manuals-on-demand design).
type HelpTool struct {
	workspace string
	manuals   map[string]string
}

func NewHelpTool(workspace string) *HelpTool {
	ws := strings.TrimRight(strings.TrimSpace(workspace), "/")
	if ws == "" {
		ws = "/opt/picoclaw/state/workspace"
	}

	manuals := map[string]string{
		"units": "在工作区 `.alice/units/` 下为每个常驻任务写一个 `<name>.json`。\n" +
			"服务示例 `{" + `"type":"service","command":"sh monitor.sh"` + "}`。退出后会自动重启。\n" +
			"定时示例 `{" + `"type":"timer","interval_seconds":300,"command":"sh update.sh"` + "}`。\n" +
			"文件变化示例 `{" + `"type":"path","watch":"inbox.json","command":"sh process.sh"` + "}`。\n" +
			"三种任务均支持 `workdir`。改完运行 `alice units apply`，查看用 `alice units`，日志用 `alice jobs tail JOB_ID`。删掉定义并再次应用可停止对应任务。脚本可以自己用 `alice say` 发消息或 `alice wake` 唤醒爱丽丝。",
		"agent": "用 `alice agent --name review-api --task '检查 API 的改动并给出结论' --workdir ./project` 创建后台代理。\n" +
			"同一个聊天、目录和名字会接着上次的会话。用 `alice jobs` 看进度、日志和停止，结束会自动通知当前聊天。可指定 `--model`。",
		"browser": "用 `run_code` 的 `runtime: node` 调用浏览器。先执行 `const page = await alice.page()`，再 `await page.goto(url)`，用 `await alice.snapshot(page)` 看页面结构。\n" +
			"可使用 Playwright 的 `page.locator`、`click`、`fill`、`evaluate`。要看截图，调用 `await tools.show(await page.screenshot())`。用 `await alice.browser()` 可以管理标签页。",
		"self_ops": fmt.Sprintf(`# 自管理与路由器运维手册

## 可自主查看与修改的配置路径
- 规则与记忆目录：%s/（SOUL.md、AGENT.md、USER.md、VOICE.md、HEARTBEAT.md、memory/、skills/、cron/），修改后下次对话立即生效。
- 主配置文件：/opt/picoclaw/launcher/config.json（已开启 hot_reload，保存后约 2 秒自动生效；修改前务必先备份并校验 JSON 合法）。
- 语音桥接可变参数：/opt/open-xiaoai-bridge/app/runtime_settings.json（纯 JSON，可调音色/语速/唤醒词/退出词/VAD 阈值，保存后约 1 秒热重载；修改前校验 JSON 合法）。

## 严格隔离的密钥文件（禁止工具读写）
- .security.yml、auth.json、mijia/auth.json、open-xiaoai-bridge/app/config.py、secrets.key、id_ed25519 等密钥文件受系统保护，工具无法直接访问。
- 查模型状态、缓存命中率或 DeepSeek 余额请直接调用 model 工具（Shell 中可用 alice model deepseek）；米家操作请直接调用 mijia 工具。

## 源码仓库与全自动自进化流程
- picoclaw 源码：https://github.com/edte/picoclaw.git（工作分支 alice-settings，非上游 main）；路由器源码目录 /opt/src/picoclaw。
- open-xiaoai-bridge 源码：https://github.com/edte/open-xiaoai-bridge.git（工作分支 alice）；路由器源码目录 /opt/src/open-xiaoai-bridge。
- 自进化上线方式：直接编辑 /opt/src/picoclaw 或 /opt/src/open-xiaoai-bridge 中的业务源码后，调用 self_evolve(action="deploy", target="picoclaw"|"oxbridge", message="改动说明")。
- 发布守护进程（alice-evolve，127.0.0.1:9099）会自动执行：安全禁区与密钥扫描 → 语法/单测/限流编译门禁（不通过直接返回报错，不动线上） → 备份旧版 → 3 秒后原子替换重启 → 15 秒健康检查 + 5 秒稳定性复检（失败自动回滚旧版） → 成功后本地 git commit 并触发备份。
- 不可自修改的安全边界：密钥守卫（filesystem.go/shell.go）、发布器自身（cmd/alice-evolve/、self_evolve.go）、Web 前端与反代边界（web/frontend/、mijia_proxy.go、gateway.go）、go.mod/go.sum、以及 oxbridge 的 config.py/core/utils/config*.py。
- 查看最近发布/回滚结果调用 self_evolve(action="status")；手动回退调用 self_evolve(action="rollback", target="picoclaw"|"oxbridge")。
- 路由器上的 /opt/picoclaw/backup-repo 是私有配置备份仓库（edte/alice-backup），不是源码仓库。

## 常用日志路径（只读排查）
- 网关日志：/opt/picoclaw/launcher/logs/gateway.log、/opt/picoclaw/agent.log
- 语音桥接日志：/tmp/oxbridge.log`, ws),

		"mijia": `# 米家智能家居操作手册

## 调用原则
1. 凡涉及实时室温、湿度、设备开关或模式状态，必须每次调用 mijia(action="get_status") 获取最新值，禁止沿用旧对话结论。
2. 优先用 mijia 工具静默执行（不唤醒小爱音箱）；仅在 mijia 无法覆盖时用 xiaoai_control 兜底。
3. 调完直接给结果，不解释内部步骤。

## 常用参数
- 查全部设备与手动场景：action="list_devices"
- 查状态：action="get_status"，传 did（优先，避免重名歧义）或 device_name
- 设属性：action="set_property"，传 did/device_name + prop_name（如 on、target-temperature、brightness）+ value
- 执行动作：action="run_action"，传 did/device_name + action_name + 可选 value 列表
- 执行场景：action="run_scene"，传 scene 名称或 ID`,

		"cron": `# 定时提醒与计划任务手册

- 一次性提醒（如“10分钟后提醒我”）：cron(action="add", at_seconds=600, message="...")
- 固定间隔重复：cron(action="add", every_seconds=3600, message="...")
- 复杂定时规则（如每天 9:00）：cron(action="add", cron_expr="0 9 * * *", message="...")
- 修改已有任务前先用 action="get" 查看完整配置，再用 action="update" 增量修改。
- 定时任务与心跳巡检产生的主动通知会自动记入唤醒时间线，后续可用 history(channel="wake") 查回原话。`,

		"memory": fmt.Sprintf(`# 长期记忆与跨端历史检索手册

## 长期记忆（%s/memory/MEMORY.md）
- 只记长期有效、会改变未来回答方式的信息：主人偏好、长期约定、居住/作息变化、新设备信息。
- 容量上限约 2500 tokens；当动态上下文末尾出现 80%% 容量提醒时，主动合并重复项、删除过期条目，必要时将长细节拆到 %s/memory/ 子文件并在 MEMORY.md 留一行索引。
- 当天/近期临时安排记入每日笔记：%s/memory/YYYYMM/YYYYMMDD.md（按北京时间日期）。

## 跨端历史检索（history 工具）
- 查找更早的聊天或跨渠道（小爱语音 / 网页 / QQ / 定时提醒）记录时，调用 history 工具。
- 中文检索优先用 2-4 字短关键词（空格分隔多个词），命中后可用 around_session + around_line 查看上下文。
- 默认只查对话原话；需要翻找之前工具/命令输出时才传 include_tools=true。`, ws, ws, ws),
	}

	return &HelpTool{
		workspace: ws,
		manuals:   manuals,
	}
}

func (t *HelpTool) Name() string {
	return HelpToolName
}

func (t *HelpTool) Description() string {
	return "Read an on-demand manual: arch (router & system architecture), units, agent, browser, self_ops, mijia, cron, or memory. Use topic=list to list topics."
}

func (t *HelpTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"topic": map[string]any{
				"type":        "string",
				"enum":        []string{"list", "arch", "self_ops", "mijia", "cron", "memory", "units", "agent", "browser"},
				"description": "Manual topic to read (or 'list' to list all topics).",
			},
		},
		"required": []string{"topic"},
	}
}

func (t *HelpTool) Execute(_ context.Context, args map[string]any) *ToolResult {
	topic, _ := args["topic"].(string)
	topic = strings.ToLower(strings.TrimSpace(topic))
	if topic == "" || topic == "list" {
		return NewToolResult("系统架构 arch、常驻任务 units、后台代理 agent、浏览器 browser、路由器管理 self_ops、米家 mijia、定时提醒 cron、长期记忆 memory")
	}
	if topic == "arch" {
		archPath := filepath.Join(t.workspace, "docs", "router-context.md")
		data, err := os.ReadFile(archPath)
		if err == nil && strings.TrimSpace(string(data)) != "" {
			return NewToolResult(string(data))
		}
		return ErrorResult(fmt.Sprintf("architecture doc not found at %s (see self_ops for basic paths)", archPath))
	}
	body, ok := t.manuals[topic]
	if !ok {
		return ErrorResult(fmt.Sprintf("unknown help topic %q; use topic=list", topic))
	}
	return NewToolResult(body)
}
