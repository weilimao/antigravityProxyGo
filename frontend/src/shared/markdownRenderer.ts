// markdownRenderer.ts: 零依赖、XSS 安全构建的纯 TypeScript Markdown 块级渲染器。
// 行内语法与安全转义解耦至 markdownInline.ts；本文件负责块级结构解析与外链点击代理封装。

import { escapeHtml, renderInlineMarkdown, sanitizeMarkdownHref } from './markdownInline';

export { escapeHtml, sanitizeMarkdownHref };

interface ListMarker {
    indent: number;
    type: 'ul' | 'ol';
    start: number;
    content: string;
}

function countIndent(line: string): number {
    let width = 0;
    for (let i = 0; i < line.length; i++) {
        const ch = line[i];
        if (ch === ' ') width += 1;
        else if (ch === '\t') width += 2;
        else break;
    }
    return width;
}

function stripIndentCols(line: string, cols: number): string {
    let removed = 0;
    let idx = 0;
    while (idx < line.length && removed < cols) {
        const ch = line[idx];
        if (ch === ' ') {
            removed += 1;
            idx += 1;
        } else if (ch === '\t') {
            removed += 2;
            idx += 1;
        } else {
            break;
        }
    }
    return line.slice(idx);
}

function leadingWsLength(line: string): number {
    let i = 0;
    while (i < line.length && (line[i] === ' ' || line[i] === '\t')) i++;
    return i;
}

function parseListMarker(line: string): ListMarker | null {
    const indent = countIndent(line);
    const trimmed = line.slice(leadingWsLength(line));
    const ulMatch = /^[-*+]\s+(.*)$/.exec(trimmed);
    if (ulMatch) {
        return { indent, type: 'ul', start: 1, content: ulMatch[1] };
    }
    const olMatch = /^(\d{1,9})[.)]\s+(.*)$/.exec(trimmed);
    if (olMatch) {
        return { indent, type: 'ol', start: Number(olMatch[1]), content: olMatch[2] };
    }
    return null;
}

function isHorizontalRule(line: string): boolean {
    return /^ {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$/.test(line);
}

function matchFenceOpen(line: string): { char: string; len: number; lang: string } | null {
    const m = /^ {0,3}(`{3,}|~{3,})([^\n]*)$/.exec(line);
    if (!m) return null;
    const fence = m[1];
    const info = m[2].trim();
    if (fence[0] === '`' && info.includes('`')) return null;
    const langToken = info.split(/\s+/)[0] || '';
    const safeLang = /^[a-zA-Z0-9_+-]+$/.test(langToken) ? langToken.toLowerCase() : '';
    return { char: fence[0], len: fence.length, lang: safeLang };
}

function matchHeading(line: string): { level: number; text: string } | null {
    const m = /^ {0,3}(#{1,6})(?:[ \t]+(.*?))?[ \t]*$/.exec(line);
    if (!m) return null;
    let text = (m[2] || '').trim();
    text = text.replace(/[ \t]+#+$/, '').trim();
    return { level: m[1].length, text };
}

function isBlockquoteLine(line: string): boolean {
    return /^ {0,3}>/.test(line);
}

function isTableSeparator(line: string): boolean {
    return /^ {0,3}\|?[ \t]*:?-{3,}:?[ \t]*(?:\|[ \t]*:?-{3,}:?[ \t]*)+\|?[ \t]*$/.test(line)
        || /^ {0,3}\|[ \t]*:?-{3,}:?[ \t]*\|[ \t]*$/.test(line);
}

function splitTableRow(line: string): string[] {
    let trimmed = line.trim();
    if (trimmed.startsWith('|')) trimmed = trimmed.slice(1);
    if (trimmed.endsWith('|') && !trimmed.endsWith('\\|')) {
        trimmed = trimmed.slice(0, -1);
    }
    const cells: string[] = [];
    let current = '';
    let inCode = false;
    for (let i = 0; i < trimmed.length; i++) {
        const ch = trimmed[i];
        if (ch === '\\' && i + 1 < trimmed.length && trimmed[i + 1] === '|') {
            current += '|';
            i++;
            continue;
        }
        if (ch === '`') {
            inCode = !inCode;
            current += ch;
            continue;
        }
        if (ch === '|' && !inCode) {
            cells.push(current.trim());
            current = '';
            continue;
        }
        current += ch;
    }
    cells.push(current.trim());
    return cells;
}

function parseTableAlignments(sepLine: string): Array<'left' | 'center' | 'right' | ''> {
    return splitTableRow(sepLine).map((cell) => {
        const c = cell.trim();
        const left = c.startsWith(':');
        const right = c.endsWith(':');
        if (left && right) return 'center';
        if (right) return 'right';
        if (left) return 'left';
        return '';
    });
}

function isBlockStarter(lines: string[], idx: number): boolean {
    const line = lines[idx];
    if (!line.trim()) return false;
    if (matchFenceOpen(line)) return true;
    if (matchHeading(line)) return true;
    if (isHorizontalRule(line)) return true;
    if (isBlockquoteLine(line)) return true;
    if (parseListMarker(line)) return true;
    if (idx + 1 < lines.length && line.includes('|') && isTableSeparator(lines[idx + 1])) {
        return true;
    }
    return false;
}

function parseListBlock(lines: string[], startIdx: number): { html: string; nextIdx: number } {
    const first = parseListMarker(lines[startIdx])!;
    const rootIndent = first.indent;
    const listType = first.type;
    const startNum = first.start;
    const itemsHtml: string[] = [];

    let i = startIdx;
    while (i < lines.length) {
        const marker = parseListMarker(lines[i]);
        if (!marker || marker.indent !== rootIndent || marker.type !== listType) {
            break;
        }

        const inlineLines: string[] = [marker.content];
        const childLines: string[] = [];
        let sawBlankInside = false;
        i++;

        while (i < lines.length) {
            const cur = lines[i];
            if (!cur.trim()) {
                let look = i + 1;
                while (look < lines.length && !lines[look].trim()) look++;
                if (look >= lines.length) {
                    i = look;
                    break;
                }
                if (countIndent(lines[look]) > rootIndent) {
                    sawBlankInside = true;
                    childLines.push('');
                    i++;
                    continue;
                }
                i = look;
                break;
            }

            if (countIndent(cur) > rootIndent) {
                const trimmedCur = cur.trimStart();
                const startsSubBlock = Boolean(
                    parseListMarker(cur)
                    || matchFenceOpen(trimmedCur)
                    || isBlockquoteLine(trimmedCur)
                    || matchHeading(trimmedCur)
                    || isHorizontalRule(trimmedCur)
                );
                if (childLines.length > 0 || sawBlankInside || startsSubBlock) {
                    childLines.push(cur);
                } else {
                    inlineLines.push(cur.trim());
                }
                i++;
                continue;
            }

            if (isBlockStarter(lines, i)) {
                break;
            }
            if (childLines.length === 0 && !sawBlankInside) {
                inlineLines.push(cur.trim());
                i++;
                continue;
            }
            break;
        }

        let isTaskItem = false;
        let taskPrefix = '';
        const taskMatch = /^\[([ xX])\]\s+(.*)$/.exec(inlineLines[0]);
        if (taskMatch) {
            isTaskItem = true;
            const checkedAttr = taskMatch[1].toLowerCase() === 'x' ? ' checked' : '';
            taskPrefix = `<input type="checkbox" class="md-task-checkbox" disabled${checkedAttr} />`;
            inlineLines[0] = taskMatch[2];
        }

        const headHtml = inlineLines.map((ln) => renderInlineMarkdown(ln)).join('<br />');

        let childHtml = '';
        if (childLines.some((ln) => ln.trim().length > 0)) {
            let minChildIndent = Infinity;
            for (const cl of childLines) {
                if (cl.trim().length > 0) {
                    minChildIndent = Math.min(minChildIndent, countIndent(cl));
                }
            }
            const dedented = childLines.map((cl) =>
                cl.trim().length > 0 ? stripIndentCols(cl, minChildIndent) : ''
            );
            childHtml = renderBlocks(dedented);
        }

        const liClass = isTaskItem ? ' class="md-task-item"' : '';
        itemsHtml.push(`<li${liClass}>${taskPrefix}${headHtml}${childHtml}</li>`);
    }

    const startAttr = listType === 'ol' && startNum !== 1 ? ` start="${startNum}"` : '';
    return {
        html: `<${listType}${startAttr}>${itemsHtml.join('')}</${listType}>`,
        nextIdx: i,
    };
}

function renderBlocks(lines: string[]): string {
    const blocks: string[] = [];
    let i = 0;

    while (i < lines.length) {
        const line = lines[i];

        if (!line.trim()) {
            i++;
            continue;
        }

        const fence = matchFenceOpen(line);
        if (fence) {
            const closeRegex = new RegExp(`^ {0,3}${fence.char}{${fence.len},}[ \\t]*$`);
            const codeLines: string[] = [];
            i++;
            while (i < lines.length && !closeRegex.test(lines[i])) {
                codeLines.push(lines[i]);
                i++;
            }
            if (i < lines.length) i++;
            const langAttr = fence.lang ? ` class="language-${fence.lang}"` : '';
            blocks.push(`<pre><code${langAttr}>${escapeHtml(codeLines.join('\n'))}</code></pre>`);
            continue;
        }

        const heading = matchHeading(line);
        if (heading) {
            blocks.push(`<h${heading.level}>${renderInlineMarkdown(heading.text)}</h${heading.level}>`);
            i++;
            continue;
        }

        if (isHorizontalRule(line)) {
            blocks.push('<hr />');
            i++;
            continue;
        }

        if (isBlockquoteLine(line)) {
            const quoteLines: string[] = [];
            while (i < lines.length && isBlockquoteLine(lines[i])) {
                quoteLines.push(lines[i].replace(/^ {0,3}>[ \t]?/, ''));
                i++;
            }
            blocks.push(`<blockquote>${renderBlocks(quoteLines)}</blockquote>`);
            continue;
        }

        if (i + 1 < lines.length && line.includes('|') && isTableSeparator(lines[i + 1])) {
            const headers = splitTableRow(line);
            const aligns = parseTableAlignments(lines[i + 1]);
            const colCount = Math.max(headers.length, aligns.length);
            i += 2;

            const bodyRows: string[][] = [];
            while (i < lines.length && lines[i].trim() && lines[i].includes('|')) {
                if (
                    matchFenceOpen(lines[i])
                    || matchHeading(lines[i])
                    || isHorizontalRule(lines[i])
                    || isBlockquoteLine(lines[i])
                ) {
                    break;
                }
                bodyRows.push(splitTableRow(lines[i]));
                i++;
            }

            const renderCell = (tag: 'th' | 'td', content: string, colIdx: number): string => {
                const align = aligns[colIdx] || '';
                const styleAttr = align ? ` style="text-align:${align}"` : '';
                return `<${tag}${styleAttr}>${renderInlineMarkdown(content)}</${tag}>`;
            };

            const thead = `<thead><tr>${Array.from({ length: colCount }, (_v, idx) =>
                renderCell('th', headers[idx] || '', idx)
            ).join('')}</tr></thead>`;

            const tbody = bodyRows.length > 0
                ? `<tbody>${bodyRows.map((row) =>
                    `<tr>${Array.from({ length: colCount }, (_v, idx) =>
                        renderCell('td', row[idx] || '', idx)
                    ).join('')}</tr>`
                ).join('')}</tbody>`
                : '';

            blocks.push(`<div class="md-table-wrap"><table>${thead}${tbody}</table></div>`);
            continue;
        }

        if (parseListMarker(line)) {
            const { html, nextIdx } = parseListBlock(lines, i);
            blocks.push(html);
            i = nextIdx;
            continue;
        }

        const paraLines: string[] = [];
        while (i < lines.length && lines[i].trim() && !isBlockStarter(lines, i)) {
            paraLines.push(lines[i].trim());
            i++;
        }
        if (paraLines.length > 0) {
            blocks.push(`<p>${paraLines.map((ln) => renderInlineMarkdown(ln)).join('<br />')}</p>`);
        }
    }

    return blocks.join('');
}

/**
 * 将 Markdown 源码渲染为安全的 HTML 字符串。
 */
export function renderMarkdownToSafeHtml(markdown: string): string {
    if (!markdown || typeof markdown !== 'string') {
        return '';
    }
    const normalized = markdown.replace(/\r\n?/g, '\n').trim();
    if (!normalized) {
        return '';
    }
    return renderBlocks(normalized.split('\n'));
}

/**
 * 为已渲染 Markdown 的容器幂等绑定外链点击代理，阻止 WebView 内部导航并通过注入回调在系统浏览器打开。
 */
export function bindMarkdownExternalLinks(
    container: HTMLElement | null,
    openExternal: (url: string) => void
): void {
    if (!container || (container as any)._mdLinkBound) {
        return;
    }
    (container as any)._mdLinkBound = true;
    container.addEventListener('click', (event: MouseEvent) => {
        const target = event.target as HTMLElement | null;
        const anchor = target && typeof target.closest === 'function'
            ? (target.closest('a[href]') as HTMLAnchorElement | null)
            : null;
        if (!anchor) return;
        const rawHref = anchor.getAttribute('href') || '';
        if (!rawHref) return;
        event.preventDefault();
        const safeHref = sanitizeMarkdownHref(rawHref);
        if (safeHref) {
            openExternal(safeHref);
        }
    });
}
