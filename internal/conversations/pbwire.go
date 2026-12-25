package conversations

import (
	"encoding/base64"
	"encoding/binary"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type pbWireField struct {
	num      uint64
	wireType uint64
	varint   uint64
	bytes    []byte
}

// iteratePBFields 以零依赖方式安全遍历 Protobuf 线格式字段，遇到畸形或截断字节时优雅停止。
func iteratePBFields(buf []byte, fn func(pbWireField) bool) {
	i := 0
	n := len(buf)
	for i < n {
		tag, read := binary.Uvarint(buf[i:])
		if read <= 0 || tag == 0 {
			return
		}
		i += read
		fnum := tag >> 3
		wt := tag & 7
		if fnum == 0 {
			return
		}

		switch wt {
		case 0: // Varint
			v, vr := binary.Uvarint(buf[i:])
			if vr <= 0 {
				return
			}
			i += vr
			if !fn(pbWireField{num: fnum, wireType: wt, varint: v}) {
				return
			}
		case 1: // 64-bit
			if i+8 > n {
				return
			}
			b := buf[i : i+8]
			i += 8
			if !fn(pbWireField{num: fnum, wireType: wt, bytes: b}) {
				return
			}
		case 2: // Length-delimited
			ln, lr := binary.Uvarint(buf[i:])
			if lr <= 0 {
				return
			}
			i += lr
			if ln > uint64(n-i) {
				return
			}
			b := buf[i : i+int(ln)]
			i += int(ln)
			if !fn(pbWireField{num: fnum, wireType: wt, bytes: b}) {
				return
			}
		case 5: // 32-bit
			if i+4 > n {
				return
			}
			b := buf[i : i+4]
			i += 4
			if !fn(pbWireField{num: fnum, wireType: wt, bytes: b}) {
				return
			}
		default:
			return
		}
	}
}

func parsePBTimestamp(buf []byte) string {
	var sec int64
	var nanos int64
	iteratePBFields(buf, func(f pbWireField) bool {
		if f.wireType != 0 {
			return true
		}
		if f.num == 1 {
			sec = int64(f.varint)
		} else if f.num == 2 {
			nanos = int64(f.varint)
		}
		return true
	})
	if sec <= 0 || sec > 4102444800 { // 合理区间校验: 1970 ~ 2100
		return ""
	}
	if nanos < 0 || nanos >= int64(time.Second) {
		nanos = 0
	}
	return time.Unix(sec, nanos).UTC().Format(time.RFC3339Nano)
}

// extractStepMetadataTimestamp 从 steps.metadata 解析步骤时间戳（优先 completed_at field 6，其次 created_at field 1）。
func extractStepMetadataTimestamp(blob []byte) string {
	if len(blob) == 0 {
		return ""
	}
	var best string
	iteratePBFields(blob, func(f pbWireField) bool {
		if f.wireType != 2 || (f.num != 1 && f.num != 6) {
			return true
		}
		if ts := parsePBTimestamp(f.bytes); ts != "" {
			if best == "" || compareTimestampStr(ts, best) > 0 {
				best = ts
			}
		}
		return true
	})
	return best
}

// extractRawSummaryCreateTime 从 conversation_summaries.raw_summary (field 7) 解析会话创建时间。
func extractRawSummaryCreateTime(blob []byte) string {
	if len(blob) == 0 {
		return ""
	}
	var createTime string
	iteratePBFields(blob, func(f pbWireField) bool {
		if f.num == 7 && f.wireType == 2 {
			if ts := parsePBTimestamp(f.bytes); ts != "" {
				createTime = ts
				return false
			}
		}
		return true
	})
	return createTime
}

// extractIDEMetadataBlob 从单会话 .db 的 trajectory_metadata_blob 中提取工作区 file:// URI 与创建时间。
func extractIDEMetadataBlob(blob []byte) (workspaceURI string, createTime string) {
	if len(blob) == 0 {
		return "", ""
	}
	var fallbackURI string
	iteratePBFields(blob, func(f pbWireField) bool {
		if f.wireType != 2 {
			return true
		}
		switch f.num {
		case 7:
			s := strings.TrimSpace(string(f.bytes))
			if strings.HasPrefix(strings.ToLower(s), "file://") {
				workspaceURI = s
			}
		case 1:
			if fallbackURI == "" {
				iteratePBFields(f.bytes, func(sf pbWireField) bool {
					if sf.num == 1 && sf.wireType == 2 {
						s := strings.TrimSpace(string(sf.bytes))
						if strings.HasPrefix(strings.ToLower(s), "file://") {
							fallbackURI = s
							return false
						}
					}
					return true
				})
			}
		case 2:
			if createTime == "" {
				createTime = parsePBTimestamp(f.bytes)
			}
		}
		return true
	})
	if workspaceURI == "" {
		workspaceURI = fallbackURI
	}
	return workspaceURI, createTime
}

func sanitizeSingleLineSnippet(raw string, maxRunes int) string {
	if raw == "" {
		return ""
	}
	// 压缩换行与多余空白为单空格，适合作为列表标题兜底
	cleaned := strings.Join(strings.Fields(raw), " ")
	if cleaned == "" {
		return ""
	}
	if maxRunes <= 0 {
		return cleaned
	}
	if utf8.RuneCountInString(cleaned) <= maxRunes {
		return cleaned
	}
	runes := []rune(cleaned)
	return string(runes[:maxRunes]) + "…"
}

// extractUserPromptFromStepPayload 从 steps.step_payload (UserInputStep field 19) 提取首条用户输入作为标题兜底。
func extractUserPromptFromStepPayload(blob []byte) string {
	if len(blob) == 0 {
		return ""
	}
	var prompt string
	iteratePBFields(blob, func(f pbWireField) bool {
		if f.num != 19 || f.wireType != 2 {
			return true
		}
		// 优先读取 field 2 (user_response)
		iteratePBFields(f.bytes, func(sf pbWireField) bool {
			if sf.num == 2 && sf.wireType == 2 {
				if utf8.Valid(sf.bytes) {
					if s := sanitizeSingleLineSnippet(string(sf.bytes), 120); s != "" {
						prompt = s
						return false
					}
				}
			}
			return true
		})
		if prompt != "" {
			return false
		}
		// 回退读取 field 3 (items[].text -> subfield 1)
		iteratePBFields(f.bytes, func(sf pbWireField) bool {
			if sf.num == 3 && sf.wireType == 2 {
				iteratePBFields(sf.bytes, func(s2 pbWireField) bool {
					if s2.num == 1 && s2.wireType == 2 && utf8.Valid(s2.bytes) {
						if s := sanitizeSingleLineSnippet(string(s2.bytes), 120); s != "" {
							prompt = s
							return false
						}
					}
					return true
				})
			}
			return prompt == ""
		})
		return prompt == ""
	})
	return prompt
}

type ideSummaryHint struct {
	Title        string
	WorkspaceURI string
}

// parseIDETrajectorySummariesBlob 解析 Antigravity IDE state.vscdb 中的 antigravityUnifiedStateSync.trajectorySummaries。
func parseIDETrajectorySummariesBlob(base64Val string) map[string]ideSummaryHint {
	trimmed := strings.TrimSpace(base64Val)
	if trimmed == "" {
		return nil
	}
	outerBytes, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil
	}

	hints := make(map[string]ideSummaryHint)
	iteratePBFields(outerBytes, func(top pbWireField) bool {
		if top.num != 1 || top.wireType != 2 {
			return true
		}
		var cid string
		var innerRaw []byte
		iteratePBFields(top.bytes, func(entry pbWireField) bool {
			if entry.wireType != 2 {
				return true
			}
			if entry.num == 1 {
				cid = strings.TrimSpace(string(entry.bytes))
			} else if entry.num == 2 {
				iteratePBFields(entry.bytes, func(valWrap pbWireField) bool {
					if valWrap.num == 1 && valWrap.wireType == 2 {
						innerRaw = valWrap.bytes
						return false
					}
					return true
				})
			}
			return true
		})
		if cid == "" || len(innerRaw) == 0 {
			return true
		}

		decoded := innerRaw
		if b, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(innerRaw))); decErr == nil && len(b) > 0 {
			decoded = b
		}

		var hint ideSummaryHint
		iteratePBFields(decoded, func(inf pbWireField) bool {
			if inf.wireType != 2 {
				return true
			}
			switch inf.num {
			case 1:
				if hint.Title == "" && utf8.Valid(inf.bytes) {
					hint.Title = strings.TrimSpace(string(inf.bytes))
				}
			case 9:
				if hint.WorkspaceURI == "" {
					iteratePBFields(inf.bytes, func(wf pbWireField) bool {
						if wf.num == 1 && wf.wireType == 2 {
							s := strings.TrimSpace(string(wf.bytes))
							if strings.HasPrefix(strings.ToLower(s), "file://") {
								hint.WorkspaceURI = s
								return false
							}
						}
						return true
					})
				}
			}
			return true
		})
		if hint.Title != "" || hint.WorkspaceURI != "" {
			hints[cid] = hint
		}
		return true
	})

	return hints
}

// parseAnnotationTitle 从 annotations/<id>.pbtxt 解析 title:"..." 字段，兼容 UTF-8 原文与 Protobuf 八进制转义。
func parseAnnotationTitle(pbtxt string) string {
	idx := strings.Index(pbtxt, "title:")
	if idx < 0 {
		return ""
	}
	rest := strings.TrimLeft(pbtxt[idx+len("title:"):], " \t")
	if len(rest) == 0 || rest[0] != '"' {
		return ""
	}
	rest = rest[1:]
	out := make([]byte, 0, len(rest))
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if ch == '"' {
			return strings.TrimSpace(string(out))
		}
		if ch == '\\' && i+1 < len(rest) {
			next := rest[i+1]
			switch next {
			case '"', '\\', '\'':
				out = append(out, next)
				i++
			case 'n':
				out = append(out, '\n')
				i++
			case 'r':
				out = append(out, '\r')
				i++
			case 't':
				out = append(out, '\t')
				i++
			default:
				// 处理 3 位八进制转义 (如 \344\270\255)
				if next >= '0' && next <= '7' && i+3 < len(rest) {
					oct := rest[i+1 : i+4]
					if val, err := strconv.ParseUint(oct, 8, 8); err == nil {
						out = append(out, byte(val))
						i += 3
						continue
					}
				}
				out = append(out, next)
				i++
			}
			continue
		}
		out = append(out, ch)
	}
	return ""
}
