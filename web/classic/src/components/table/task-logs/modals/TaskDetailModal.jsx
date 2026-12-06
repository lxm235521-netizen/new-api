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

import React, { useMemo } from 'react';
import { Button, Modal, Space, Tabs, TabPane, Tag, Typography } from '@douyinfe/semi-ui';
import { IconCopy } from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';
import { copy, showError, showSuccess } from '../../../../helpers';

const { Text } = Typography;

const formatJson = (value) => {
  if (value === null || value === undefined) return '';
  if (typeof value === 'string') {
    try {
      return JSON.stringify(JSON.parse(value), null, 2);
    } catch {
      return value;
    }
  }
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
};

const CodeBlock = ({ value }) => (
  <pre
    style={{
      margin: 0,
      padding: 16,
      background: '#1f2430',
      color: '#e6e6e6',
      borderRadius: 8,
      overflow: 'auto',
      maxHeight: '52vh',
      fontSize: 12,
      lineHeight: 1.7,
      whiteSpace: 'pre-wrap',
      wordBreak: 'break-all',
    }}
  >
    {value}
  </pre>
);

export default function TaskDetailModal({
  visible,
  task,
  onClose,
  t: tProp,
}) {
  const { t: translate } = useTranslation();
  const t = tProp || translate;

  const detailJson = useMemo(() => {
    if (!task) return '';
    const detail = { ...task };
    delete detail.data;
    delete detail.request_curl;
    return formatJson(detail);
  }, [task]);

  const upstreamJson = useMemo(
    () => formatJson(task?.data),
    [task?.data],
  );

  const handleCopy = async (value) => {
    if (await copy(value)) {
      showSuccess(t('已复制'));
    } else {
      showError(t('无法复制到剪贴板，请手动复制'));
    }
  };

  if (!task) return null;

  const hasRequestCurl = Boolean(task.request_curl);

  return (
    <Modal
      title={
        <Space>
          <span>{t('任务详情')}</span>
          <Text type='tertiary' size='small'>
            {task.task_id}
          </Text>
          <Tag color={task.status === 'SUCCESS' ? 'green' : 'blue'} shape='circle'>
            {task.status || '-'}
          </Tag>
        </Space>
      }
      visible={visible}
      onCancel={onClose}
      footer={null}
      width={900}
      bodyStyle={{ padding: 16 }}
    >
      <Tabs type='line'>
        <TabPane tab={t('任务详情')} itemKey='detail'>
          <Space vertical align='start' style={{ width: '100%' }}>
            <Button
              size='small'
              icon={<IconCopy />}
              onClick={() => handleCopy(detailJson)}
            >
              {t('复制详情')}
            </Button>
            <CodeBlock value={detailJson} />
          </Space>
        </TabPane>

        {hasRequestCurl ? (
          <TabPane tab={t('用户原始请求')} itemKey='request'>
            <Space vertical align='start' style={{ width: '100%' }}>
              <div className='text-xs text-gray-500'>
                {t('Authorization 已脱敏，仅展示客户端原始请求。')}
              </div>
              <Button
                size='small'
                icon={<IconCopy />}
                onClick={() => handleCopy(task.request_curl)}
              >
                {t('复制 curl')}
              </Button>
              <CodeBlock value={task.request_curl} />
            </Space>
          </TabPane>
        ) : null}

        <TabPane tab={t('上游响应')} itemKey='upstream'>
          <Space vertical align='start' style={{ width: '100%' }}>
            <Button
              size='small'
              icon={<IconCopy />}
              onClick={() => handleCopy(upstreamJson || '')}
            >
              {t('复制响应')}
            </Button>
            <CodeBlock value={upstreamJson || t('无上游响应')} />
          </Space>
        </TabPane>
      </Tabs>
    </Modal>
  );
}
