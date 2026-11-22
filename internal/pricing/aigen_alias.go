// Package pricing: aigen_alias.go —— Stage 2: AI 模型别名归一化 + 二次公开目录查价。
//
// 用途:当 Stage 1 规则查表未能命中带有特殊前缀、后缀、渠道别名或日期标签的模型时,
// 先让 AI 判断每个模型实际对应的标准官方型号 ID(并附上目录词元召回的候选列表供参考),
// 再拿归一化后的标准型号 ID 回查 PricingCatalog,从而对代理别名模型也能拿到真实的公开价格。
package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const aiAliasBatchSize = 15

// aiAliasEntry 是 AI 型号归一化返回的 JSON 单条映射。
type aiAliasEntry struct {
	Name      string `json:"name"`
	Canonical string `json:"canonical"`
}

// BuildModelAliasPrompt 构造「只判断真实对应标准型号,不猜价格」的归一化提示词,
// 并为每个待识别模型附带从公开目录词元召回的真实候选 ID 列表。
func BuildModelAliasPrompt(models []string, rawNameMap map[string]string, catalog *PricingCatalog) string {
	var b strings.Builder
	b.WriteString("你是 AI 模型命名与路由映射专家。下面是一批带有代理前缀、档位后缀、渠道别名或非标准命名的模型。\n")
	b.WriteString("请判断每个模型实际上对应的是哪一个标准公开官方模型 ID(去掉前缀/后缀/别名后的真实模型名)。\n\n")
	b.WriteString("严格要求:\n")
	b.WriteString("1. 仅输出一个 JSON 数组,不要 markdown 代码块标记(```),不要解释文字,首字符必须是 '['。\n")
	b.WriteString(`2. 每个元素形如 {"name":"我提供的原模型名","canonical":"真实标准模型ID"}。` + "\n")
	b.WriteString("3. name 必须原样回传每行给出的目标名称(不含括号内提示)。\n")
	b.WriteString("4. 若下方「参考目录候选」中已有对应的真实型号,请优先原样选用最匹配的标准 ID(例如 google/gemini-2.5-flash、anthropic/claude-sonnet-4-6、google/gemini-4-hydrogen);\n")
	b.WriteString("   若参考候选中没有但你确知其公开标准名(如 gpt-4o、deepseek-chat),也可直接填写标准名;\n")
	b.WriteString("   若它确实是完全私有的内部模型、无法对应到任何公开型号,canonical 填 \"\"。\n")
	b.WriteString("5. 严禁随意跨代/跨档位胡乱映射(例如不能把 flash 映射到 pro,也不能把 4.6 映射到 3.5)。\n\n")
	b.WriteString(fmt.Sprintf("待识别模型列表(共 %d 个):", len(models)))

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
		if catalog != nil {
			query := m
			if rawNameMap != nil && strings.TrimSpace(rawNameMap[m]) != "" {
				query = rawNameMap[m]
			}
			if suggestions := catalog.SuggestCatalogIDs(query, 6); len(suggestions) > 0 {
				b.WriteString(" | 参考目录候选: [")
				b.WriteString(strings.Join(suggestions, ", "))
				b.WriteString("]")
			}
		}
	}
	b.WriteString("\n\n现在请直接输出 JSON 数组,第一个字符必须是 '['。")
	return b.String()
}

// extractAliasMap 从 AI 返回文本稳健抽取 name(小写) -> canonical 标准模型 ID 映射。
func extractAliasMap(text string) map[string]string {
	out := make(map[string]string)
	var entries []aiAliasEntry

	tryParse := func(segment string) bool {
		for _, cand := range scanBalancedJSONArrays(segment) {
			var list []aiAliasEntry
			if err := json.Unmarshal([]byte(cand), &list); err == nil {
				for _, item := range list {
					if strings.TrimSpace(item.Name) != "" {
						entries = list
						return true
					}
				}
			}
		}
		return false
	}

	for _, block := range extractFencedBlocks(text) {
		if tryParse(block) {
			break
		}
	}
	if len(entries) == 0 {
		tryParse(text)
	}

	for _, e := range entries {
		k := strings.ToLower(strings.TrimSpace(e.Name))
		v := strings.TrimSpace(e.Canonical)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

// resolveRemainingViaAIAlias 是 Stage 2 通用编排函数(供模型模式与账号模式共用):
// 调用注入的 invokeAI 获取别名->标准型号映射,再回查 catalog;返回(二次命中结果, 仍未命中列表)。
// 若某批 AI 调用本身出错,本函数不阻断主流程,将未识别项原样交由 Stage 3 兜底处理。
func resolveRemainingViaAIAlias(
	ctx context.Context,
	catalog *PricingCatalog,
	remaining []string,
	rawNameMap map[string]string,
	invokeAI func(prompt string) (string, error),
) (map[string]AIPriceResult, []string) {
	resolved := make(map[string]AIPriceResult)
	if catalog == nil || len(remaining) == 0 || invokeAI == nil {
		return resolved, remaining
	}

	var stillRemaining []string
	batches := splitStringBatches(remaining, aiAliasBatchSize)
	for _, batch := range batches {
		prompt := BuildModelAliasPrompt(batch, rawNameMap, catalog)
		reply, err := invokeAI(prompt)
		if err != nil {
			catalog.logf("AI 型号归一化调用异常(%v),本批 %d 个模型转交 Stage 3 估算", err, len(batch))
			stillRemaining = append(stillRemaining, batch...)
			continue
		}
		aliasMap := extractAliasMap(reply)
		for _, name := range batch {
			canon := aliasMap[strings.ToLower(strings.TrimSpace(name))]
			if canon == "" && rawNameMap != nil {
				if raw := strings.ToLower(strings.TrimSpace(rawNameMap[name])); raw != "" {
					canon = aliasMap[raw]
				}
			}
			if canon == "" {
				stillRemaining = append(stillRemaining, name)
				continue
			}
			cp, ok := catalog.Lookup(ctx, canon, normalizeModelSeparator(canon))
			if !ok {
				stillRemaining = append(stillRemaining, name)
				continue
			}
			resolved[name] = catalogHitToAIResult(name, cp, canon)
		}
	}
	catalog.logf("AI 型号归一化二次查表完成: 新增命中 %d 个, 剩余 %d 个交由 Stage 3 估算", len(resolved), len(stillRemaining))
	return resolved, stillRemaining
}
