// markdownInline.ts: 零依赖 Markdown 行内语法解析与 XSS 安全清洗核心。
// 职责：HTML 实体转义、链接/图片协议白名单校验、行内代码保护、链接/自动链接与强调语法转换。

const PLACEHOLDER_PREFIX = '\u0000MD:';
const PLACEHOLDER_SUFFIX = '\u0000';
const ALLOWED_LINK_PROTOCOLS = new Set(['http:', 'https:', 'mailto:']);
const ALLOWED_IMAGE_PROTOCOLS = new Set(['http:', 'https:']);

interface InlineToken {
    html: string;
    plain: string;
}

export function escapeHtml(raw: string): string {
    return String(raw ?? '')
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
}

/**
 * 校验并清洗 Markdown 链接地址。
 * 仅放行 http://、https:// 与 mailto: 协议，其余一律拦截返回 null。
 */
export function sanitizeMarkdownHref(rawUrl: string): string | null {
    return sanitizeUrlByProtocols(rawUrl, ALLOWED_LINK_PROTOCOLS);
}

function sanitizeImageSrc(rawUrl: string): string | null {
    return sanitizeUrlByProtocols(rawUrl, ALLOWED_IMAGE_PROTOCOLS);
}

function sanitizeUrlByProtocols(rawUrl: string, allowed: Set<string>): string | null {
    if (!rawUrl || typeof rawUrl !== 'string') return null;
    // 剔除首尾空白与 ASCII 控制字符，阻断 `java\tscript:` 等绕过手法
    const cleaned = rawUrl.replace(/[\u0000-\u001F\u007F]/g, '').trim();
    if (!cleaned) return null;
    try {
        const parsed = new URL(cleaned);
        if (!allowed.has(parsed.protocol.toLowerCase())) {
            return null;
        }
        if ((parsed.protocol === 'http:' || parsed.protocol === 'https:') && !parsed.hostname) {
            return null;
        }
        return cleaned;
    } catch {
        return null;
    }
}

function applyEscapedEmphasis(input: string): string {
    let text = escapeHtml(input);
    text = text.replace(/\*\*\*([^\s*](?:.*?[^\s*])?)\*\*\*/g, '<strong><em>$1</em></strong>');
    text = text.replace(/\*\*([^\s*](?:.*?[^\s*])?)\*\*/g, '<strong>$1</strong>');
    text = text.replace(/(^|[^\w])__([^\s_](?:.*?[^\s_])?)__(?=$|[^\w])/g, '$1<strong>$2</strong>');
    text = text.replace(/~~([^\s~](?:.*?[^\s~])?)~~/g, '<del>$1</del>');
    text = text.replace(/(?<!\*)\*([^\s*](?:[^*]*?[^\s*])?)\*(?!\*)/g, '<em>$1</em>');
    text = text.replace(/(^|[^\w])_([^\s_](?:[^_]*?[^\s_])?)_(?=$|[^\w])/g, '$1<em>$2</em>');
    return text;
}

/**
 * 扫描并提取行内代码片段（支持单反引号与多反引号），通过占位符保护内部文本不被后续语法误伤。
 */
function extractInlineCode(input: string, pushToken: (html: string, plain: string) => string): string {
    let out = '';
    let i = 0;
    while (i < input.length) {
        if (input[i] === '\\' && i + 1 < input.length && input[i + 1] === '`') {
            out += '\\`';
            i += 2;
            continue;
        }
        if (input[i] !== '`') {
            out += input[i];
            i++;
            continue;
        }
        let tickEnd = i;
        while (tickEnd < input.length && input[tickEnd] === '`') tickEnd++;
        const tickCount = tickEnd - i;

        let search = tickEnd;
        let closeStart = -1;
        while (search < input.length) {
            if (input[search] === '`') {
                let runEnd = search;
                while (runEnd < input.length && input[runEnd] === '`') runEnd++;
                if (runEnd - search === tickCount) {
                    closeStart = search;
                    break;
                }
                search = runEnd;
            } else {
                search++;
            }
        }

        if (closeStart === -1) {
            out += input.slice(i, tickEnd);
            i = tickEnd;
            continue;
        }

        let code = input.slice(tickEnd, closeStart);
        if (code.length >= 2 && code.startsWith(' ') && code.endsWith(' ') && /[^ ]/.test(code)) {
            code = code.slice(1, -1);
        }
        out += pushToken(`<code>${escapeHtml(code)}</code>`, code);
        i = closeStart + tickCount;
    }
    return out;
}

/**
 * 扫描并提取 Markdown 链接 `[text](url)` 与图片 `![alt](url)`（支持 URL 内一级平衡括号）。
 */
function extractMarkdownLinksAndImages(
    input: string,
    allowLinks: boolean,
    pushToken: (html: string, plain: string) => string,
    renderLabel: (label: string) => string,
    resolvePlain: (raw: string) => string
): string {
    let out = '';
    let i = 0;
    while (i < input.length) {
        const isImage = input[i] === '!' && i + 1 < input.length && input[i + 1] === '[';
        const isLink = input[i] === '[';
        if (!isImage && !isLink) {
            out += input[i];
            i++;
            continue;
        }
        const bracketStart = isImage ? i + 1 : i;
        let depth = 0;
        let bracketEnd = -1;
        for (let j = bracketStart; j < input.length; j++) {
            if (input[j] === '\\' && j + 1 < input.length) {
                j++;
                continue;
            }
            if (input[j] === '[') depth++;
            else if (input[j] === ']') {
                depth--;
                if (depth === 0) {
                    bracketEnd = j;
                    break;
                }
            }
        }
        if (bracketEnd === -1 || bracketEnd + 1 >= input.length || input[bracketEnd + 1] !== '(') {
            out += input[i];
            i++;
            continue;
        }

        // 查找匹配的闭合 `)`（支持 URL 中带有一层平衡括号）
        let parenDepth = 0;
        let parenEnd = -1;
        for (let j = bracketEnd + 2; j < input.length; j++) {
            const ch = input[j];
            if (ch === '\\' && j + 1 < input.length) {
                j++;
                continue;
            }
            if (ch === '(') {
                parenDepth++;
            } else if (ch === ')') {
                if (parenDepth === 0) {
                    parenEnd = j;
                    break;
                }
                parenDepth--;
            }
        }
        if (parenEnd === -1) {
            out += input[i];
            i++;
            continue;
        }

        const labelText = input.slice(bracketStart + 1, bracketEnd);
        const destRaw = input.slice(bracketEnd + 2, parenEnd).trim();
        const destMatch = /^<([^>]+)>(?:\s+["'][^"']*["'])?$/.exec(destRaw)
            || /^(\S+)(?:\s+["'][^"']*["'])?$/.exec(destRaw);
        const rawHref = destMatch ? destMatch[1] : '';

        if (isImage) {
            const plainAlt = resolvePlain(labelText);
            const safeSrc = sanitizeImageSrc(rawHref);
            if (safeSrc) {
                out += pushToken(
                    `<img src="${escapeHtml(safeSrc)}" alt="${escapeHtml(plainAlt)}" loading="lazy" />`,
                    plainAlt
                );
            } else {
                out += pushToken(escapeHtml(plainAlt), plainAlt);
            }
            i = parenEnd + 1;
            continue;
        }

        const renderedLabel = renderLabel(labelText);
        const plainLabel = resolvePlain(labelText);
        if (allowLinks) {
            const safeHref = sanitizeMarkdownHref(rawHref);
            if (safeHref) {
                out += pushToken(
                    `<a href="${escapeHtml(safeHref)}" target="_blank" rel="noopener noreferrer">${renderedLabel}</a>`,
                    plainLabel
                );
            } else {
                // 非法协议（如 javascript: / data:）降级为纯文本，绝不生成可点击标签
                out += pushToken(renderedLabel, plainLabel);
            }
        } else {
            out += pushToken(renderedLabel, plainLabel);
        }
        i = parenEnd + 1;
    }
    return out;
}

function extractBareUrls(input: string, pushToken: (html: string, plain: string) => string): string {
    const trailingPunct = /[.,;:!?。，；：！？、》」』】）)\]]$/;
    return input.replace(/https?:\/\/[^\s<>"'\u0000]+/g, (rawMatch) => {
        let url = rawMatch;
        let suffix = '';
        while (url.length > 8 && trailingPunct.test(url)) {
            const last = url[url.length - 1];
            if (last === ')') {
                const opens = (url.match(/\(/g) || []).length;
                const closes = (url.match(/\)/g) || []).length;
                if (closes <= opens) break;
            }
            suffix = last + suffix;
            url = url.slice(0, -1);
        }
        const safeHref = sanitizeMarkdownHref(url);
        if (!safeHref) return rawMatch;
        const escaped = escapeHtml(safeHref);
        return pushToken(
            `<a href="${escaped}" target="_blank" rel="noopener noreferrer">${escaped}</a>`,
            safeHref
        ) + suffix;
    });
}

export function renderInlineMarkdown(raw: string, allowLinks = true): string {
    if (!raw) return '';
    // 按 CommonMark 规范将 NUL 替换为 U+FFFD，确保占位符零碰撞
    let text = raw.replace(/\u0000/g, '\uFFFD');

    const tokens: InlineToken[] = [];
    const pushToken = (html: string, plain: string): string => {
        const id = tokens.length;
        tokens.push({ html, plain });
        return `${PLACEHOLDER_PREFIX}${id}${PLACEHOLDER_SUFFIX}`;
    };
    const tokenRegex = new RegExp(`${PLACEHOLDER_PREFIX}(\\d+)${PLACEHOLDER_SUFFIX}`, 'g');
    const resolvePlain = (src: string): string => {
        let out = src;
        for (let pass = 0; pass < 4 && out.includes(PLACEHOLDER_PREFIX); pass++) {
            out = out.replace(tokenRegex, (_m, idStr: string) => tokens[Number(idStr)]?.plain ?? '');
        }
        return out;
    };

    // 1. 优先提取并保护行内代码
    text = extractInlineCode(text, pushToken);

    // 2. 提取反斜杠转义字符
    text = text.replace(/\\([\\`*_{}[\]()#+\-.!~|><])/g, (_m, ch: string) => pushToken(escapeHtml(ch), ch));

    // 3. 提取 Markdown 链接与图片（标签内部共享占位符并执行安全转义与强调解析）
    text = extractMarkdownLinksAndImages(
        text,
        allowLinks,
        pushToken,
        (label) => applyEscapedEmphasis(label),
        resolvePlain
    );

    // 4. 提取尖括号自动链接与裸 URL（先于 HTML 转义，防止查询串 `&` 被提前转义）
    if (allowLinks) {
        text = text.replace(/<(https?:\/\/[^\s<>]+|mailto:[^\s<>]+)>/gi, (full, url: string) => {
            const safeHref = sanitizeMarkdownHref(url);
            if (!safeHref) return full;
            const display = safeHref.replace(/^mailto:/i, '');
            return pushToken(
                `<a href="${escapeHtml(safeHref)}" target="_blank" rel="noopener noreferrer">${escapeHtml(display)}</a>`,
                display
            );
        });
        text = extractBareUrls(text, pushToken);
    }

    // 5. 强制 HTML 转义剩余全部原始文本，再应用行内强调与删除线语法
    text = applyEscapedEmphasis(text);

    // 6. 还原占位符（兼容链接文本内嵌行内代码的嵌套还原）
    for (let pass = 0; pass < 4 && text.includes(PLACEHOLDER_PREFIX); pass++) {
        text = text.replace(tokenRegex, (_m, idStr: string) => tokens[Number(idStr)]?.html ?? '');
    }
    return text;
}
