package patch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// ASAR Format Header Structure:
// Offset 0-3:   uint32 = 4
// Offset 4-7:   uint32 = headerSize (JSON size + padding + 8)
// Offset 8-11:  uint32 = headerSize - 4
// Offset 12-15: uint32 = jsonSize
// Offset 16..:  JSON Header
// After JSON:   Padding to 4-byte boundary
// After Padding: Files payload

type AsarFile struct {
	Path           string
	Offset         int64
	Size           int64
	EntryMap       map[string]interface{}
	OriginalOffset int64
}

func readUint32(b []byte, offset int) uint32 {
	return uint32(b[offset]) | uint32(b[offset+1])<<8 | uint32(b[offset+2])<<16 | uint32(b[offset+3])<<24
}

func writeUint32(b []byte, offset int, val uint32) {
	b[offset] = byte(val)
	b[offset+1] = byte(val >> 8)
	b[offset+2] = byte(val >> 16)
	b[offset+3] = byte(val >> 24)
}

func walkAsarTree(tree map[string]interface{}, currentPath string, files *[]AsarFile) {
	for name, val := range tree {
		entry, ok := val.(map[string]interface{})
		if !ok {
			continue
		}

		nextPath := name
		if currentPath != "" {
			nextPath = currentPath + "/" + name
		}

		if subFiles, exists := entry["files"].(map[string]interface{}); exists {
			walkAsarTree(subFiles, nextPath, files)
		} else if offsetStr, exists := entry["offset"].(string); exists {
			offset, _ := strconv.ParseInt(offsetStr, 10, 64)
			size := int64(0)
			if sizeVal, exists := entry["size"]; exists {
				switch s := sizeVal.(type) {
				case float64:
					size = int64(s)
				case int64:
					size = s
				case int:
					size = int64(s)
				}
			}

			*files = append(*files, AsarFile{
				Path:           nextPath,
				Offset:         offset,
				Size:           size,
				EntryMap:       entry,
				OriginalOffset: offset,
			})
		}
	}
}

const (
	asarInjectedMarker    = "// INJECTED BY ANTIGRAVITY PROXY DESKTOP"
	asarLanguageServerRel = "dist/languageServer.js"
	asarDefaultBlockSize  = 4 * 1024 * 1024
	asarInjectedBlock     = `
        // INJECTED BY ANTIGRAVITY PROXY DESKTOP
        env['HTTP_PROXY']  = 'http://127.0.0.1:18443';
        env['HTTPS_PROXY'] = 'http://127.0.0.1:18443';
        env['http_proxy']  = 'http://127.0.0.1:18443';
        env['https_proxy'] = 'http://127.0.0.1:18443';
        env['NO_PROXY']    = 'localhost,127.0.0.1';
        env['no_proxy']    = 'localhost,127.0.0.1';`
)

// updateAsarEntryIntegrity 在 ASAR 条目包含 integrity 元数据时同步重算 SHA256 哈希与分块摘要。
func updateAsarEntryIntegrity(entryMap map[string]interface{}, content []byte) {
	integrityMap, ok := entryMap["integrity"].(map[string]interface{})
	if !ok || integrityMap == nil {
		return
	}

	if alg, ok := integrityMap["algorithm"].(string); ok && alg != "" && !strings.EqualFold(alg, "SHA256") {
		return
	}

	blockSize := asarDefaultBlockSize
	if rawBS, exists := integrityMap["blockSize"]; exists {
		switch bs := rawBS.(type) {
		case float64:
			if int(bs) > 0 {
				blockSize = int(bs)
			}
		case int64:
			if int(bs) > 0 {
				blockSize = int(bs)
			}
		case int:
			if bs > 0 {
				blockSize = bs
			}
		}
	}

	wholeSum := sha256.Sum256(content)
	integrityMap["hash"] = hex.EncodeToString(wholeSum[:])

	numBlocks := 0
	if len(content) > 0 {
		numBlocks = (len(content) + blockSize - 1) / blockSize
	}
	blocks := make([]string, 0, numBlocks)
	for off := 0; off < len(content); off += blockSize {
		end := off + blockSize
		if end > len(content) {
			end = len(content)
		}
		blockSum := sha256.Sum256(content[off:end])
		blocks = append(blocks, hex.EncodeToString(blockSum[:]))
	}
	integrityMap["blocks"] = blocks
}

// removeProxyInjectedBlock 精准剥离 dist/languageServer.js 中由代理工具注入的环境变量代码块，
// 保留同一文件或同包中用户自行添加的其他代码与个性化插件修改。
func removeProxyInjectedBlock(content string) string {
	cleaned := strings.ReplaceAll(content, strings.ReplaceAll(asarInjectedBlock, "\n", "\r\n"), "")
	cleaned = strings.ReplaceAll(cleaned, asarInjectedBlock, "")

	if !strings.Contains(cleaned, asarInjectedMarker) {
		return cleaned
	}

	// 兜底按行剥离（应对缩进或行尾符略有差异的注入块）
	lines := strings.SplitAfter(cleaned, "\n")
	var out strings.Builder
	out.Grow(len(cleaned))

	skipEnvLines := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, asarInjectedMarker) {
			skipEnvLines = 6
			continue
		}
		if skipEnvLines > 0 && strings.HasPrefix(trimmed, "env['") && (strings.Contains(trimmed, "_PROXY'") || strings.Contains(trimmed, "_proxy'")) {
			skipEnvLines--
			continue
		}
		skipEnvLines = 0
		out.WriteString(line)
	}
	return out.String()
}

// rewriteAsarEntry 以局部外科手术方式读取并重写 ASAR 包中的单一目标文件，
// 其他文件、新增资源、用户美化插件及头部自定义字段均保持原样不动。
func rewriteAsarEntry(asarPath, targetRelPath string, transform func(original string) (updated string, skip bool, err error)) (bool, error) {
	if _, err := os.Stat(asarPath); os.IsNotExist(err) {
		return false, fmt.Errorf("app.asar 未找到: %s", asarPath)
	}

	asarData, err := os.ReadFile(asarPath)
	if err != nil {
		return false, err
	}

	if len(asarData) < 16 {
		return false, errors.New("无效的 app.asar 文件（大小不足 16 字节）")
	}

	magic := readUint32(asarData, 0)
	headerSize := readUint32(asarData, 4)
	size2 := readUint32(asarData, 8)
	jsonSize := readUint32(asarData, 12)

	if magic != 4 || size2 != headerSize-4 {
		return false, errors.New("无效的 ASAR 文件格式（Pickle 头部校验失败）")
	}

	if int(16+jsonSize) > len(asarData) {
		return false, errors.New("无效的 ASAR 文件格式（JSON 头部长度超出文件边界）")
	}

	jsonBytes := asarData[16 : 16+jsonSize]
	var root map[string]interface{}
	if err := json.Unmarshal(jsonBytes, &root); err != nil {
		return false, fmt.Errorf("解析 ASAR 头部 JSON 失败: %v", err)
	}

	filesMap, ok := root["files"].(map[string]interface{})
	if !ok {
		return false, errors.New("无效的 ASAR 头部，未找到 files 根目录")
	}

	var files []AsarFile
	walkAsarTree(filesMap, "", &files)

	var targetFile *AsarFile
	for i := range files {
		if files[i].Path == targetRelPath {
			targetFile = &files[i]
			break
		}
	}
	if targetFile == nil {
		return false, fmt.Errorf("未在 app.asar 中找到 %s", targetRelPath)
	}

	payloadOffset := int64(8 + headerSize)
	fileStart := payloadOffset + targetFile.Offset
	fileEnd := fileStart + targetFile.Size
	if fileStart < payloadOffset || fileEnd > int64(len(asarData)) {
		return false, fmt.Errorf("%s 数据超出 ASAR 文件边界", targetRelPath)
	}

	originalContent := string(asarData[fileStart:fileEnd])
	updatedContent, skip, err := transform(originalContent)
	if err != nil {
		return false, err
	}
	if skip {
		return false, nil
	}

	newBytes := []byte(updatedContent)
	newSize := int64(len(newBytes))
	diffSize := newSize - targetFile.Size

	targetFile.EntryMap["size"] = newSize
	targetFile.Size = newSize
	updateAsarEntryIntegrity(targetFile.EntryMap, newBytes)

	for i := range files {
		if files[i].OriginalOffset > targetFile.OriginalOffset {
			files[i].Offset += diffSize
			files[i].EntryMap["offset"] = strconv.FormatInt(files[i].Offset, 10)
		}
	}

	var jsonBuf bytes.Buffer
	enc := json.NewEncoder(&jsonBuf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(root); err != nil {
		return false, fmt.Errorf("序列化新 ASAR 头部失败: %v", err)
	}
	newJsonBytes := bytes.TrimRight(jsonBuf.Bytes(), "\n")

	newJsonSize := uint32(len(newJsonBytes))
	paddingSize := uint32(0)
	if newJsonSize%4 != 0 {
		paddingSize = 4 - (newJsonSize % 4)
	}
	newHeaderSize := newJsonSize + paddingSize + 8

	var outBuf bytes.Buffer
	if growCap := len(asarData) + int(diffSize) + 64; growCap > 0 {
		outBuf.Grow(growCap)
	}

	headerBytes := make([]byte, 16)
	writeUint32(headerBytes, 0, 4)
	writeUint32(headerBytes, 4, newHeaderSize)
	writeUint32(headerBytes, 8, newHeaderSize-4)
	writeUint32(headerBytes, 12, newJsonSize)
	outBuf.Write(headerBytes)
	outBuf.Write(newJsonBytes)
	if paddingSize > 0 {
		outBuf.Write(make([]byte, paddingSize))
	}

	sort.SliceStable(files, func(i, j int) bool {
		return files[i].OriginalOffset < files[j].OriginalOffset
	})

	for _, f := range files {
		if f.Path == targetRelPath {
			outBuf.Write(newBytes)
			continue
		}
		fStart := payloadOffset + f.OriginalOffset
		fEnd := fStart + f.Size
		if fStart < payloadOffset || fEnd > int64(len(asarData)) {
			return false, fmt.Errorf("ASAR 条目 %s 数据越界", f.Path)
		}
		outBuf.Write(asarData[fStart:fEnd])
	}

	if err := writeFileAtomic(asarPath, outBuf.Bytes()); err != nil {
		return false, err
	}
	return true, nil
}

func writeFileAtomic(targetPath string, data []byte) error {
	tmpPath := targetPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return os.WriteFile(targetPath, data, 0644)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return os.WriteFile(targetPath, data, 0644)
	}
	return nil
}

// PatchAsar reads an Electron app.asar file and injects proxy configuration into
// dist/languageServer.js without overwriting or modifying user-installed plugins.
func PatchAsar(asarPath, caCertPath string, logCallback func(string)) error {
	if logCallback == nil {
		logCallback = func(string) {}
	}

	written, err := rewriteAsarEntry(asarPath, asarLanguageServerRel, func(originalJs string) (string, bool, error) {
		markerCount := strings.Count(originalJs, asarInjectedMarker)
		if markerCount == 1 && strings.Contains(originalJs, "env['HTTP_PROXY']") {
			logCallback("ℹ️ languageServer.js already contains patch, skipping write.")
			return "", true, nil
		}

		cleanedJs := originalJs
		if markerCount > 0 {
			cleanedJs = removeProxyInjectedBlock(cleanedJs)
		}

		idx := strings.Index(cleanedJs, "setupNodeWrapper)(env)")
		if idx == -1 {
			idx = strings.Index(cleanedJs, "setupNodeWrapper)(process.env)")
		}
		if idx == -1 {
			return "", false, errors.New("未能在 languageServer.js 中找到 setupNodeWrapper(env) 注入点")
		}

		stmtEnd := idx
		for stmtEnd < len(cleanedJs) && cleanedJs[stmtEnd] != ';' {
			stmtEnd++
		}
		if stmtEnd < len(cleanedJs) {
			stmtEnd++
		}

		stmtStart := idx
		for stmtStart > 0 && cleanedJs[stmtStart] != '\n' && cleanedJs[stmtStart] != ';' && cleanedJs[stmtStart] != '{' {
			stmtStart--
		}
		if stmtStart > 0 {
			stmtStart++
		}

		wrapperCall := cleanedJs[stmtStart:stmtEnd]
		injectStr := wrapperCall + asarInjectedBlock
		newJs := cleanedJs[:stmtStart] + injectStr + cleanedJs[stmtEnd:]

		logCallback("📝 Injected proxy env vars into languageServer.js.")
		return newJs, false, nil
	})
	if err != nil {
		return err
	}
	if written {
		logCallback("📦 Repacked app.asar successfully.")
	}
	return nil
}

// RestoreAsar surgically removes the proxy injection block from dist/languageServer.js
// inside app.asar, preserving all user-installed plugins and custom modifications.
func RestoreAsar(asarPath string) error {
	if _, err := os.Stat(asarPath); os.IsNotExist(err) {
		return nil
	}

	written, err := rewriteAsarEntry(asarPath, asarLanguageServerRel, func(originalJs string) (string, bool, error) {
		if !strings.Contains(originalJs, asarInjectedMarker) {
			return "", true, nil
		}
		cleanedJs := removeProxyInjectedBlock(originalJs)
		if cleanedJs == originalJs {
			return "", true, nil
		}
		return cleanedJs, false, nil
	})
	if err != nil {
		return err
	}
	if written {
		fmt.Println("[ASAR Patcher] Surgically removed proxy patch from app.asar (user plugins preserved).")
	}
	return nil
}
