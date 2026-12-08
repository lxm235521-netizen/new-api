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

import React, { useState } from 'react';
import {
  Banner,
  Button,
  Empty,
  Modal,
  Spin,
  Switch,
  Tabs,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { IconCopy } from '@douyinfe/semi-icons';
import { copy, showError, showSuccess } from '../../../../helpers';
import JsonPayloadView, {
  PlainBodyView,
} from '../../../common/JsonPayloadView';

const { Text } = Typography;

const ANOMALY_LABELS = {
  no_reply: '模型没有返回正文',
  thinking_only: '思考过程占满了输出预算',
  length_cut: '被 max_tokens 截断',
  safety_block: '被安全策略拦截',
  upstream_error: '上游返回错误',
};

function formatBytes(bytes) {
  const value = Number(bytes);
  if (!Number.isFinite(value) || value <= 0) {
    return '-';
  }
  if (value < 1024) {
    return `${value} B`;
  }
  if (value < 1024 * 1024) {
    return `${(value / 1024).toFixed(1)} KB`;
  }
  return `${(value / 1024 / 1024).toFixed(2)} MB`;
}

function buildAnomalyText(summary, t) {
  const anomalies = Array.isArray(summary?.anomalies)
    ? summary.anomalies.filter(Boolean)
    : [];
  if (!anomalies.length) {
    return '';
  }
  return anomalies.map((code) => t(ANOMALY_LABELS[code] || code)).join('；');
}

const LogPayloadModal = ({
  showLogPayloadModal,
  setShowLogPayloadModal,
  logPayloadTarget,
  logPayloadData,
  logPayloadLoading,
  t,
}) => {
  // 默认还原字面量转义序列（\n、\t），避免用户看到一堆反斜杠。
  const [unescape, setUnescape] = useState(true);

  const input = logPayloadData?.input;
  const output = logPayloadData?.output;
  const summary = logPayloadData?.summary || {};
  const anomalyText = buildAnomalyText(summary, t);

  const copyText = async (value) => {
    if (!value) {
      return;
    }
    if (await copy(value)) {
      showSuccess(t('已复制'));
      return;
    }
    showError(t('无法复制到剪贴板，请手动复制'));
  };

  const renderBody = (body, kind) => {
    if (!body) {
      return (
        <Empty
          description={t('本次请求没有留存正文')}
          style={{ padding: '28px 0' }}
        />
      );
    }
    if (!body.visible) {
      return (
        <Empty
          description={
            body.reason === 'decode_failed'
              ? t('正文解码失败')
              : t('仅管理员可见')
          }
          style={{ padding: '28px 0' }}
        />
      );
    }
    if (kind === 'input') {
      return (
        <JsonPayloadView
          content={body.content}
          unescape={unescape}
          emptyText={t('（空）')}
          t={t}
        />
      );
    }
    return (
      <PlainBodyView
        content={body.content}
        unescape={unescape}
        emptyText={t('模型没有返回正文')}
        t={t}
      />
    );
  };

  const renderFooterBar = (body) => (
    <div
      style={{
        display: 'flex',
        justifyContent: 'space-between',
        alignItems: 'center',
        gap: 12,
        marginBottom: 8,
        flexWrap: 'wrap',
      }}
    >
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: 8,
          flexWrap: 'wrap',
        }}
      >
        <Text type='tertiary' size='small'>
          {t('原始大小')}: {formatBytes(body?.bytes)}
        </Text>
        {body?.truncated ? (
          <Tag color='orange' size='small'>
            {t('内容过大，已截断')}
          </Tag>
        ) : null}
      </div>
      <div style={{ display: 'flex', alignItems: 'center', gap: 12 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
          <Text type='tertiary' size='small'>
            {t('还原转义字符')}
          </Text>
          <Switch size='small' checked={unescape} onChange={setUnescape} />
        </div>
        <Button
          icon={<IconCopy />}
          theme='borderless'
          type='tertiary'
          size='small'
          onClick={() => copyText(body?.content)}
          disabled={!body?.visible || !body?.content}
        >
          {t('复制')}
        </Button>
      </div>
    </div>
  );

  return (
    <Modal
      title={t('请求与回复正文')}
      visible={showLogPayloadModal}
      onCancel={() => setShowLogPayloadModal(false)}
      footer={null}
      centered
      closable
      maskClosable
      width={860}
    >
      <div style={{ padding: '4px 20px 20px' }}>
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            gap: 8,
            marginBottom: 10,
            fontSize: 12,
            color: 'var(--semi-color-text-2)',
          }}
        >
          {logPayloadTarget?.modelName ? (
            <Tag color='blue' size='small'>
              {logPayloadTarget.modelName}
            </Tag>
          ) : null}
          {logPayloadTarget?.isStream ? (
            <Tag color='cyan' size='small'>
              {t('流式')}
            </Tag>
          ) : null}
          {logPayloadTarget?.createdAt ? (
            <Text type='tertiary' size='small'>
              {logPayloadTarget.createdAt}
            </Text>
          ) : null}
          {logPayloadTarget?.requestId ? (
            <Text type='tertiary' size='small'>
              {t('Request ID')}: {logPayloadTarget.requestId}
            </Text>
          ) : null}
        </div>

        {anomalyText ? (
          <Banner
            type='danger'
            description={`${t('本次回复异常')}：${anomalyText}`}
            closable={false}
            style={{ marginBottom: 12 }}
          />
        ) : null}

        {summary?.finish_reason ? (
          <Text
            type='tertiary'
            size='small'
            style={{ display: 'block', marginBottom: 8 }}
          >
            {t('结束原因')}: {summary.finish_reason}
          </Text>
        ) : null}

        <Spin spinning={!!logPayloadLoading}>
          {logPayloadData ? (
            <Tabs type='line' defaultActiveKey='input'>
              <Tabs.TabPane tab={t('请求输入')} itemKey='input'>
                {renderFooterBar(input)}
                <div
                  style={{
                    maxHeight: '58vh',
                    overflowY: 'auto',
                    paddingRight: 4,
                  }}
                >
                  {renderBody(input, 'input')}
                </div>
              </Tabs.TabPane>
              <Tabs.TabPane tab={t('回复正文')} itemKey='output'>
                {renderFooterBar(output)}
                <div
                  style={{
                    maxHeight: '58vh',
                    overflowY: 'auto',
                    paddingRight: 4,
                  }}
                >
                  {renderBody(output, 'output')}
                </div>
              </Tabs.TabPane>
            </Tabs>
          ) : (
            <div style={{ minHeight: 160 }} />
          )}
        </Spin>
      </div>
    </Modal>
  );
};

export default LogPayloadModal;
