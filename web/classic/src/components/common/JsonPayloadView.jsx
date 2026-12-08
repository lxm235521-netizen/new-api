/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

import React, { useMemo, useState } from 'react';
import { Typography } from '@douyinfe/semi-ui';

/**
 * 请求正文 / 回复正文的美化展示。
 *
 * 设计目标：**绝不把 `\n`、`\t` 这类转义序列直接甩给用户**。
 *   - 输入是 JSON 时，渲染成"键值树"而不是 JSON.stringify 的字符串，
 *     字符串值里的换行会变成真实的换行；
 *   - 遇到被上游二次转义的内容（字面量 `\n` 两个字符），按开关还原成换行；
 *   - 非 JSON（例如透传的 SSE 原文）退化为保留换行的纯文本。
 *
 * 安全性：全部通过 React 文本节点渲染，不使用 dangerouslySetInnerHTML。
 */

const MONO_FONT =
  'ui-monospace, SFMono-Regular, SF Mono, Menlo, Consolas, "Liberation Mono", monospace';

// 超过这个大小就不做 JSON 解析/渲染，直接按纯文本展示，避免一次性创建上万个节点。
const MAX_JSON_RENDER_SIZE = 256 * 1024;

/**
 * 把字面量转义序列还原成真实字符。
 * 只在"没有任何真实换行"时生效，避免误伤本来就正常的文本。
 * 例如上游返回 "content":"第一行\\n第二行"（JSON 里是双反斜杠），
 * 解析后字符串里是两字符 `\` + `n`，这里还原成换行。
 */
export function normalizeEscapedText(value) {
  if (typeof value !== 'string' || value === '') {
    return value;
  }
  if (value.includes('\n') || value.includes('\r')) {
    return value;
  }
  if (
    !value.includes('\\n') &&
    !value.includes('\\r') &&
    !value.includes('\\t')
  ) {
    return value;
  }
  return value
    .replace(/\\r\\n/g, '\n')
    .replace(/\\n/g, '\n')
    .replace(/\\r/g, '\n')
    .replace(/\\t/g, '\t');
}

function tryParseJson(content) {
  if (typeof content !== 'string') {
    return { ok: false };
  }
  const trimmed = content.trim();
  if (!trimmed) {
    return { ok: false };
  }
  if (trimmed.length > MAX_JSON_RENDER_SIZE) {
    return { ok: false, tooLarge: true };
  }
  if (trimmed[0] !== '{' && trimmed[0] !== '[') {
    return { ok: false };
  }
  try {
    return { ok: true, value: JSON.parse(trimmed) };
  } catch (e) {
    return { ok: false };
  }
}

const styles = {
  key: {
    color: 'var(--semi-color-text-1)',
    fontWeight: 600,
  },
  string: {
    color: 'var(--semi-color-text-0)',
  },
  number: {
    color: '#d97706',
  },
  boolean: {
    color: '#7c3aed',
  },
  nullish: {
    color: 'var(--semi-color-text-2)',
    fontStyle: 'italic',
  },
  row: {
    display: 'flex',
    alignItems: 'flex-start',
    gap: 6,
    minWidth: 0,
  },
  block: {
    whiteSpace: 'pre-wrap',
    wordBreak: 'break-word',
    padding: '6px 10px',
    borderRadius: 8,
    border: '1px solid var(--semi-color-border)',
    background: 'var(--semi-color-fill-0)',
    marginTop: 2,
    lineHeight: 1.7,
    maxHeight: 320,
    overflowY: 'auto',
  },
};

function isPrimitive(value) {
  return (
    value === null ||
    value === undefined ||
    typeof value === 'string' ||
    typeof value === 'number' ||
    typeof value === 'boolean'
  );
}

function PrimitiveValue({ value, unescape }) {
  if (value === null || value === undefined) {
    return <span style={styles.nullish}>null</span>;
  }
  if (typeof value === 'boolean') {
    return <span style={styles.boolean}>{String(value)}</span>;
  }
  if (typeof value === 'number') {
    return <span style={styles.number}>{String(value)}</span>;
  }
  const text = unescape ? normalizeEscapedText(value) : value;
  if (text === '') {
    return <span style={styles.nullish}>（空）</span>;
  }
  const isBlock = text.includes('\n') || text.length > 60;
  if (!isBlock) {
    return <span style={styles.string}>{text}</span>;
  }
  return <div style={styles.block}>{text}</div>;
}

function JsonNode({ label, value, depth, unescape }) {
  const indent = { paddingLeft: depth > 0 ? 12 : 0 };
  const labelNode =
    label !== undefined && label !== null ? (
      <span style={{ ...styles.key, flex: '0 0 auto' }}>{label}</span>
    ) : null;

  if (isPrimitive(value)) {
    const primitive = <PrimitiveValue value={value} unescape={unescape} />;
    if (!labelNode) {
      return <div style={indent}>{primitive}</div>;
    }
    return (
      <div style={{ ...indent, ...styles.row }}>
        {labelNode}
        <span style={{ color: 'var(--semi-color-text-3)' }}>:</span>
        <span style={{ minWidth: 0, flex: 1 }}>{primitive}</span>
      </div>
    );
  }

  const isArray = Array.isArray(value);
  const entries = isArray
    ? value.map((item, index) => [String(index), item])
    : Object.entries(value || {});

  if (entries.length === 0) {
    return (
      <div style={{ ...indent, ...styles.row }}>
        {labelNode}
        {labelNode ? (
          <span style={{ color: 'var(--semi-color-text-3)' }}>:</span>
        ) : null}
        <span style={styles.nullish}>{isArray ? '[]' : '{}'}</span>
      </div>
    );
  }

  const children = (
    <div
      style={{
        marginLeft: 8,
        paddingLeft: 10,
        borderLeft: '1px solid var(--semi-color-border)',
        display: 'flex',
        flexDirection: 'column',
        gap: 4,
        minWidth: 0,
      }}
    >
      {entries.map(([key, child]) => (
        <JsonNode
          key={key}
          label={key}
          value={child}
          depth={depth + 1}
          unescape={unescape}
        />
      ))}
    </div>
  );

  if (!labelNode) {
    return <div style={indent}>{children}</div>;
  }

  return (
    <div style={indent}>
      <div style={styles.row}>
        {labelNode}
        <span style={{ color: 'var(--semi-color-text-3)' }}>
          {isArray ? `[${entries.length}]` : '{…}'}
        </span>
      </div>
      {children}
    </div>
  );
}

/**
 * 正文展示组件。
 *
 * @param {string} content 原始正文
 * @param {boolean} unescape 是否还原字面量转义序列（默认开启）
 * @param {string} emptyText 空内容时的提示
 */
export default function JsonPayloadView({
  content,
  unescape = true,
  emptyText = '（空）',
  t,
}) {
  const parsed = useMemo(() => tryParseJson(content), [content]);

  if (!content) {
    return (
      <Typography.Text type='tertiary' size='small'>
        {emptyText}
      </Typography.Text>
    );
  }

  const containerStyle = {
    fontFamily: MONO_FONT,
    fontSize: 12.5,
    lineHeight: 1.75,
    whiteSpace: 'pre-wrap',
    wordBreak: 'break-word',
    color: 'var(--semi-color-text-0)',
    minWidth: 0,
  };

  if (!parsed.ok) {
    const text = unescape ? normalizeEscapedText(content) : content;
    return (
      <div style={containerStyle}>
        {parsed.tooLarge ? (
          <Typography.Text type='tertiary' size='small'>
            {t?.('正文较大，已按纯文本展示') || '正文较大，已按纯文本展示'}
          </Typography.Text>
        ) : null}
        {text}
      </div>
    );
  }

  return (
    <div style={containerStyle}>
      <JsonNode value={parsed.value} depth={0} unescape={unescape} />
    </div>
  );
}

/**
 * 给输出正文用的轻量纯文本渲染（保留换行、还原转义）。
 */
export function PlainBodyView({ content, unescape = true, emptyText, t }) {
  if (!content) {
    return (
      <Typography.Text type='tertiary' size='small'>
        {emptyText || t?.('（空）') || '（空）'}
      </Typography.Text>
    );
  }
  const text = unescape ? normalizeEscapedText(content) : content;
  return (
    <div
      style={{
        fontFamily: MONO_FONT,
        fontSize: 13,
        lineHeight: 1.8,
        whiteSpace: 'pre-wrap',
        wordBreak: 'break-word',
        color: 'var(--semi-color-text-0)',
      }}
    >
      {text}
    </div>
  );
}
