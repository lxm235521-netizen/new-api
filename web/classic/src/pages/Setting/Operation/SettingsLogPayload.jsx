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

import React, { useEffect, useRef, useState } from 'react';
import {
  Banner,
  Button,
  Col,
  Descriptions,
  Form,
  Row,
  Spin,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import {
  API,
  compareObjects,
  showError,
  showSuccess,
  showWarning,
} from '../../../helpers';
import { useTranslation } from 'react-i18next';

const { Text } = Typography;

const FIELD_KEYS = {
  enabled: 'log_payload_setting.enabled',
  mode: 'log_payload_setting.mode',
  samplePercent: 'log_payload_setting.sample_percent',
  models: 'log_payload_setting.models',
  userVisibleModels: 'log_payload_setting.user_visible_models',
  retentionHours: 'log_payload_setting.retention_hours',
  maxInputBytes: 'log_payload_setting.max_input_bytes',
  maxOutputBytes: 'log_payload_setting.max_output_bytes',
  maxTotalMB: 'log_payload_setting.max_total_mb',
  redactBase64: 'log_payload_setting.redact_base64',
  inputRootOnly: 'log_payload_setting.input_root_only',
};

const defaultInputs = {
  [FIELD_KEYS.enabled]: false,
  [FIELD_KEYS.mode]: 'always',
  [FIELD_KEYS.samplePercent]: 100,
  [FIELD_KEYS.models]: '',
  [FIELD_KEYS.userVisibleModels]: '',
  [FIELD_KEYS.retentionHours]: 168,
  [FIELD_KEYS.maxInputBytes]: 131072,
  [FIELD_KEYS.maxOutputBytes]: 131072,
  [FIELD_KEYS.maxTotalMB]: 2048,
  [FIELD_KEYS.redactBase64]: true,
  [FIELD_KEYS.inputRootOnly]: false,
};

function formatBytes(bytes) {
  const value = Number(bytes);
  if (!Number.isFinite(value) || value <= 0) {
    return '0 B';
  }
  if (value < 1024) {
    return `${value} B`;
  }
  if (value < 1024 * 1024) {
    return `${(value / 1024).toFixed(1)} KB`;
  }
  return `${(value / 1024 / 1024).toFixed(2)} MB`;
}

function formatTime(timestamp) {
  const value = Number(timestamp);
  if (!Number.isFinite(value) || value <= 0) {
    return '-';
  }
  return new Date(value * 1000).toLocaleString();
}

export default function SettingsLogPayload(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [inputs, setInputs] = useState(defaultInputs);
  const [inputsRow, setInputsRow] = useState(defaultInputs);
  const [stats, setStats] = useState(null);
  const [statsLoading, setStatsLoading] = useState(false);
  const refForm = useRef();

  const modeOptions = [
    { value: 'always', label: t('白名单内全部留存') },
    { value: 'anomaly', label: t('仅异常请求留存') },
    { value: 'sample', label: t('按比例采样') },
    { value: 'off', label: t('不采集') },
  ];

  function handleFieldChange(fieldName) {
    return (value) => {
      setInputs((previous) => ({ ...previous, [fieldName]: value }));
    };
  }

  function onSubmit() {
    const updateArray = compareObjects(inputs, inputsRow);
    if (!updateArray.length) {
      return showWarning(t('你似乎并没有修改什么'));
    }
    const requestQueue = updateArray.map((item) =>
      API.put('/api/option/', {
        key: item.key,
        value: String(inputs[item.key]),
      }),
    );
    setLoading(true);
    Promise.all(requestQueue)
      .then((res) => {
        if (res.includes(undefined)) {
          return showError(t('部分保存失败，请重试'));
        }
        showSuccess(t('保存成功'));
        setInputsRow({ ...inputs });
        props.refresh?.();
        loadStats();
      })
      .catch(() => {
        showError(t('保存失败，请重试'));
      })
      .finally(() => {
        setLoading(false);
      });
  }

  async function loadStats() {
    setStatsLoading(true);
    try {
      const res = await API.get('/api/log/payload/stats');
      if (res.data?.success) {
        setStats(res.data.data);
      }
    } catch (error) {
      // 统计仅用于展示，失败不打断设置页面
    } finally {
      setStatsLoading(false);
    }
  }

  async function purgeExpired() {
    const hours =
      Number(inputs[FIELD_KEYS.retentionHours]) ||
      defaultInputs[FIELD_KEYS.retentionHours];
    const before = Math.floor(Date.now() / 1000) - hours * 3600;
    setLoading(true);
    try {
      const res = await API.delete('/api/log/payload', {
        data: { mode: 'before', before },
      });
      if (res.data?.success) {
        showSuccess(
          t('已清理 {{count}} 条过期正文', {
            count: res.data.data?.deleted ?? 0,
          }),
        );
        loadStats();
      } else {
        showError(res.data?.message || t('清理失败'));
      }
    } catch (error) {
      showError(t('清理失败'));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    const currentInputs = {};
    for (const key in props.options) {
      if (!Object.keys(inputs).includes(key)) {
        continue;
      }
      if (typeof inputs[key] === 'boolean') {
        currentInputs[key] =
          props.options[key] === 'true' || props.options[key] === true;
      } else if (typeof inputs[key] === 'number') {
        const parsed = parseInt(props.options[key], 10);
        currentInputs[key] = Number.isNaN(parsed) ? inputs[key] : parsed;
      } else {
        currentInputs[key] = props.options[key];
      }
    }
    const merged = { ...inputs, ...currentInputs };
    setInputs(merged);
    setInputsRow(merged);
    if (refForm.current) {
      refForm.current.setValues(merged);
    }
  }, [props.options]);

  useEffect(() => {
    loadStats();
  }, []);

  return (
    <Spin spinning={loading}>
      <Form
        values={inputs}
        getFormApi={(formAPI) => (refForm.current = formAPI)}
        style={{ marginBottom: 15 }}
      >
        <Form.Section text={t('日志正文留存')}>
          <Banner
            type='info'
            description={t(
              '只对「采集模型」白名单内的模型留存正文，白名单为空则一律不采集。输入保存完整请求体，仅管理员可见；输出只保存模型回复正文，不保存思考内容与其余参数。保留期按小时计算，过期由后台任务自动清理。',
            )}
            style={{ marginBottom: 16 }}
          />
          <Row gutter={16}>
            <Col xs={24} sm={12} md={8}>
              <Form.Switch
                field={FIELD_KEYS.enabled}
                label={t('启用正文留存')}
                extraText={t('默认关闭，关闭时不产生任何开销')}
                size='default'
                checkedText='｜'
                uncheckedText='〇'
                onChange={handleFieldChange(FIELD_KEYS.enabled)}
              />
            </Col>
            <Col xs={24} sm={12} md={8}>
              <Form.Select
                field={FIELD_KEYS.mode}
                label={t('采集模式')}
                optionList={modeOptions}
                style={{ width: '100%' }}
                onChange={handleFieldChange(FIELD_KEYS.mode)}
                disabled={!inputs[FIELD_KEYS.enabled]}
              />
            </Col>
            <Col xs={24} sm={12} md={8}>
              <Form.InputNumber
                field={FIELD_KEYS.samplePercent}
                label={t('采样比例 (%)')}
                extraText={t('仅「按比例采样」模式生效')}
                min={1}
                max={100}
                precision={0}
                onChange={handleFieldChange(FIELD_KEYS.samplePercent)}
                disabled={
                  !inputs[FIELD_KEYS.enabled] ||
                  inputs[FIELD_KEYS.mode] !== 'sample'
                }
              />
            </Col>
          </Row>

          <Row gutter={16}>
            <Col xs={24} sm={12} md={12}>
              <Form.Input
                field={FIELD_KEYS.models}
                label={t('采集模型')}
                extraText={t(
                  '逗号分隔，支持 * 通配与前缀匹配；留空表示不采集任何模型',
                )}
                placeholder='gemini-3.8-flash*,gemini-4-argon*'
                onChange={handleFieldChange(FIELD_KEYS.models)}
                showClear
                disabled={!inputs[FIELD_KEYS.enabled]}
              />
            </Col>
            <Col xs={24} sm={12} md={12}>
              <Form.Input
                field={FIELD_KEYS.userVisibleModels}
                label={t('输出对用户可见的模型')}
                extraText={t('留空表示所有模型的输出都仅管理员可见')}
                placeholder='gemini-3.8-flash-lite'
                onChange={handleFieldChange(FIELD_KEYS.userVisibleModels)}
                showClear
                disabled={!inputs[FIELD_KEYS.enabled]}
              />
            </Col>
          </Row>

          <Row gutter={16}>
            <Col xs={24} sm={12} md={6}>
              <Form.InputNumber
                field={FIELD_KEYS.retentionHours}
                label={t('保留时长 (小时)')}
                extraText={t('最小 1 小时，默认 168（7 天）')}
                min={1}
                max={8760}
                precision={0}
                onChange={handleFieldChange(FIELD_KEYS.retentionHours)}
                disabled={!inputs[FIELD_KEYS.enabled]}
              />
            </Col>
            <Col xs={24} sm={12} md={6}>
              <Form.InputNumber
                field={FIELD_KEYS.maxTotalMB}
                label={t('存储预算 (MB)')}
                extraText={t('超过预算后停止写入')}
                min={64}
                precision={0}
                onChange={handleFieldChange(FIELD_KEYS.maxTotalMB)}
                disabled={!inputs[FIELD_KEYS.enabled]}
              />
            </Col>
            <Col xs={24} sm={12} md={6}>
              <Form.InputNumber
                field={FIELD_KEYS.maxInputBytes}
                label={t('单条输入上限 (字节)')}
                min={1024}
                precision={0}
                onChange={handleFieldChange(FIELD_KEYS.maxInputBytes)}
                disabled={!inputs[FIELD_KEYS.enabled]}
              />
            </Col>
            <Col xs={24} sm={12} md={6}>
              <Form.InputNumber
                field={FIELD_KEYS.maxOutputBytes}
                label={t('单条输出上限 (字节)')}
                min={1024}
                precision={0}
                onChange={handleFieldChange(FIELD_KEYS.maxOutputBytes)}
                disabled={!inputs[FIELD_KEYS.enabled]}
              />
            </Col>
          </Row>

          <Row gutter={16}>
            <Col xs={24} sm={12} md={8}>
              <Form.Switch
                field={FIELD_KEYS.redactBase64}
                label={t('替换大块 base64')}
                extraText={t('把图片/音频的 base64 换成占位符，显著省空间')}
                size='default'
                checkedText='｜'
                uncheckedText='〇'
                onChange={handleFieldChange(FIELD_KEYS.redactBase64)}
                disabled={!inputs[FIELD_KEYS.enabled]}
              />
            </Col>
            <Col xs={24} sm={12} md={8}>
              <Form.Switch
                field={FIELD_KEYS.inputRootOnly}
                label={t('输入仅 root 可见')}
                extraText={t('关闭时具备审计权限的管理员也可以查看输入')}
                size='default'
                checkedText='｜'
                uncheckedText='〇'
                onChange={handleFieldChange(FIELD_KEYS.inputRootOnly)}
                disabled={!inputs[FIELD_KEYS.enabled]}
              />
            </Col>
          </Row>

          <Row style={{ marginTop: 8 }}>
            <Button size='default' onClick={onSubmit}>
              {t('保存日志正文设置')}
            </Button>
          </Row>
        </Form.Section>
      </Form>

      <Spin spinning={statsLoading}>
        <div>
          <Typography.Title heading={6} style={{ marginTop: 4 }}>
            {t('留存用量')}
          </Typography.Title>
          <Descriptions
            data={[
              {
                key: t('记录条数'),
                value: stats?.stats?.total_count ?? '-',
              },
              {
                key: t('占用空间'),
                value: formatBytes(stats?.stats?.stored_bytes),
              },
              {
                key: t('原始正文总量'),
                value: formatBytes(stats?.stats?.origin_bytes),
              },
              {
                key: t('最早记录'),
                value: formatTime(stats?.stats?.earliest),
              },
              {
                key: t('最新记录'),
                value: formatTime(stats?.stats?.latest),
              },
              {
                key: t('写入队列'),
                value: `${stats?.queue?.queued ?? 0} / ${stats?.queue?.capacity ?? 0}${
                  stats?.queue?.dropped
                    ? `（${t('已丢弃')} ${stats.queue.dropped}）`
                    : ''
                }`,
              },
            ]}
          />
          {Array.isArray(stats?.stats?.models) &&
          stats.stats.models.length > 0 ? (
            <div style={{ marginTop: 12 }}>
              <Text type='tertiary' size='small'>
                {t('按模型分布（前 10）')}
              </Text>
              <div
                style={{
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 4,
                  marginTop: 6,
                }}
              >
                {stats.stats.models.map((item) => (
                  <div
                    key={item.model_name}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      gap: 10,
                      fontSize: 12,
                    }}
                  >
                    <Tag color='grey' size='small'>
                      {item.model_name || '-'}
                    </Tag>
                    <Text type='tertiary' size='small'>
                      {item.count} {t('条')} · {formatBytes(item.stored)}
                    </Text>
                  </div>
                ))}
              </div>
            </div>
          ) : null}
          <Row style={{ marginTop: 14 }}>
            <Button
              size='default'
              onClick={loadStats}
              style={{ marginRight: 8 }}
            >
              {t('刷新用量')}
            </Button>
            <Button size='default' type='danger' onClick={purgeExpired}>
              {t('立即清理过期正文')}
            </Button>
          </Row>
        </div>
      </Spin>
    </Spin>
  );
}
