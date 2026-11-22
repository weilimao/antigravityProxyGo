// Package pricing: aigen_prompt.go —— AI 一键生成计费的提示词构造。
//
// 从 aigen.go 抽离的纯函数 buildPricingPrompt,职责单一便于单测与改写。
//
// 去幻觉重写要点(相对旧版):
//   - 旧版开篇"基于你的训练知识"诱导模型走纯知识路径,本版改为显式驱动模型优先调用
//     google_search 工具检索各厂商官网定价页,基于检索到的真实公开标价填写;
//   - 旧版第 6 条"不确定就基于相邻型号估算,不许返回 0/空"是幻觉核心指令源,
//     本版改为"检索后仍无法确信则给最合理估算,并在 estimated 字段标 true",
//     允许 AI 诚实标注不确定性,而非强制编一个数字压回去;
//   - JSON schema 扩展:元素新增可选 estimated(bool)与 source_url(string)字段,
//     供后端切分 Grounded/Estimated 标记与来源 URL 透出给前端。
package pricing

import (
	"fmt"
	"strings"
)

// buildPricingPrompt 构造让 AI 给一批模型生成 USD/每百万 tokens 单价的提示词。
//
// 强约束:
//   - 优先调用 google_search 工具检索厂商官网定价页(openai/anthropic/google/deepseek 等),
//     从检索结果中提取真实公开标价,而非凭记忆编造;
//   - 仅输出 JSON 数组、顺序与输入一致、首字符为 '[';
//   - 不确信时给最合理估算并标 estimated:true,不强制 0/空,允许诚实标注;
//   - cached 未公布按 input×0.25 估算并标 estimated:true。
//
// 模型名作为键保留原始基名(已由前端清洗掉前缀)直接回传。
func buildPricingPrompt(models []string) string {
	return BuildPricingPromptWithRawNames(models, nil, true)
}

// BuildPricingPrompt 导出给其他模块(如 aigen_model.go)复用标准计费分析提示词构造。
func BuildPricingPrompt(models []string) string {
	return buildPricingPrompt(models)
}

// BuildPricingPromptForChat 为无联网搜索工具的通用聊天模型(/v1/chat/completions)构造定价提示词。
// 显式禁止虚构引用来源,要求对不确信或较新型号诚实标注 estimated:true。
func BuildPricingPromptForChat(models []string, rawNameMap map[string]string) string {
	return BuildPricingPromptWithRawNames(models, rawNameMap, false)
}

// BuildPricingPromptWithRawNames 构造计费分析提示词,支持传入原始完整模型标识(含厂商前缀)
// 与是否具备联网检索工具开关。JSON 输出的 name 字段仍强制回传清洗后的基名。
func BuildPricingPromptWithRawNames(models []string, rawNameMap map[string]string, hasSearchTool bool) string {
	var b strings.Builder
	b.WriteString("你是资深的云模型计费定价分析师。请为下面这批 AI 模型给出准确的官方 API 定价。")
	if hasSearchTool {
		b.WriteString("请优先调用 google_search 工具,逐一检索各模型的厂商官方公开定价页")
		b.WriteString("(如 https://openai.com/api/pricing/、https://www.anthropic.com/pricing、")
		b.WriteString("https://ai.google.dev/gemini/pricing、https://api-docs.deepseek.com/quick_start/pricing 等),")
		b.WriteString("基于检索到的真实公开标价填写单价。")
	} else {
		b.WriteString("当前通道不具备实时联网搜索工具,请仅在你高度确信该模型官方公开标价时填写 estimated:false;")
		b.WriteString("对于你不够确定、未公开发布或发布时间较晚的模型,必须将 estimated 标为 true。")
	}
	b.WriteString("单位统一为 USD/每百万 Tokens(United States Dollar per one million tokens),")
	b.WriteString("包含输入(input)、输出(output)、缓存命中(cached)三类单价。\n\n")
	b.WriteString("严格要求:\n")
	b.WriteString("1. 仅输出一个 JSON 数组,绝对不要 markdown 代码块标记(```),不要任何解释性前言或总结,")
	b.WriteString("回答的第一个字符必须是 '['。\n")
	b.WriteString("2. 数组长度与顺序必须与下方输入模型列表完全一致,每个元素形如 ")
	b.WriteString(`{"name":"模型名","input":数值,"output":数值,"cached":数值,"estimated":是否估算,"source_url":"引用URL"}` + "。\n")
	b.WriteString("3. name 字段必须原样回传每行括号外给出的目标模型名称(不要改名,不要附带括号说明或厂商前缀)。\n")
	if hasSearchTool {
		b.WriteString("4. 对每个模型,请先用 google_search 工具检索其厂商官方定价页,从检索结果中提取真实公开的")
		b.WriteString("input/output/cached 单价(精确到 6 位小数)。若确信检索到的是官方真实标价,")
		b.WriteString("estimated 字段填 false,source_url 填该官方定价页 URL。\n")
	} else {
		b.WriteString("4. 若你确信记得该模型的官方公开标价(精确到 6 位小数),estimated 填 false,source_url 填官方定价页 URL(不确定则留空字符串,严禁编造 URL)。\n")
	}
	b.WriteString("5. cached 是缓存命中读取(cache read)单价。各厂常用口径:Google/DeepSeek/Anthropic 的缓存命中价通常约为输入价的 0.1~0.25 倍。")
	b.WriteString("若该模型明确公布缓存定价用公布值;若未公布,则按 input 单价乘以 0.25 估算填入 cached 字段,")
	b.WriteString("并把该条的 estimated 字段标为 true。\n")
	b.WriteString("6. 若仍无法确信该模型存在、属于衍生档位后缀(如 -low/-medium/-high/-xhigh/-thinking/-worker/-sonar)或内部代号(如 gemini-4-hydrogen/neon 等),")
	b.WriteString("请结合同品牌同系列相邻档位(如 Flash 级 / Pro 级 / Opus 级)的公开定价规律给出最合理的非零参考估算值,")
	b.WriteString("并务必把 estimated 标为 true(前端会醒目标注「估算」供人工复核)。\n")
	b.WriteString("7. 禁止把 input/output 写成 0、空或 null;cached 同样不允许为空或 null。\n")
	b.WriteString("8. source_url 仅在有真实来源时填入;无明确来源时留空字符串 \"\"。\n\n")
	b.WriteString("需定价的模型列表(共 ")
	b.WriteString(fmt.Sprintf("%d 个):", len(models)))
	for _, m := range models {
		b.WriteString("\n- ")
		b.WriteString(m)
		if rawNameMap != nil {
			if raw := strings.TrimSpace(rawNameMap[m]); raw != "" && !strings.EqualFold(raw, m) {
				b.WriteString(" (原始完整标识: ")
				b.WriteString(raw)
				b.WriteString(")")
			}
		}
	}
	b.WriteString("\n\n现在请直接输出 JSON 数组,第一个字符必须是 '['。")
	return b.String()
}

