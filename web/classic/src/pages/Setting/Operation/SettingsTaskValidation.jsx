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

import React, { useEffect, useMemo, useState } from 'react';
import {
  AutoComplete,
  Button,
  Col,
  Input,
  Modal,
  Radio,
  RadioGroup,
  Row,
  Select,
  Space,
  Switch,
  Table,
  Typography,
} from '@douyinfe/semi-ui';
import { IconDelete, IconEdit, IconPlus } from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';
import { API, showError, showSuccess } from '../../../helpers';

const KEY = 'task_validation_setting.rules';
const DEFAULT_REQUIRED = ['seconds', 'resolution', 'prompt', 'aspect_ratio'];
const DEFAULT_RESOLUTIONS = ['480p', '720p', '768p', '1080p', '2k', '4k'];
const DEFAULT_ASPECT_RATIOS = ['16:9', '9:16'];
const DEFAULT_SECONDS = { mode: 'range', min: 5, max: 15 };

const { Text } = Typography;

const emptyDraft = () => ({
  id: '',
  scope: 'channel',
  channels: [],
  model: '',
  enabled: true,
  useDefaults: true,
  secondsText: '5-15',
  resolutionsText: DEFAULT_RESOLUTIONS.join(','),
  aspectRatiosText: DEFAULT_ASPECT_RATIOS.join(','),
});

const parseRules = (raw) => {
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw);
    const rules = Array.isArray(parsed) ? parsed : parsed?.rules;
    return Array.isArray(rules) ? rules : [];
  } catch {
    return [];
  }
};

const parseCommaList = (value) =>
  String(value || '')
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean);

const parseSeconds = (value) => {
  const text = String(value || '').trim();
  if (!text) return { ...DEFAULT_SECONDS };
  if (text.includes('-')) {
    const [min, max] = text.split('-').map((item) => Number(item.trim()));
    return { mode: 'range', min: min || 5, max: max || 15 };
  }
  const values = parseCommaList(text)
    .map((item) => Number(item))
    .filter((item) => Number.isInteger(item) && item > 0);
  return values.length > 0
    ? { mode: 'values', values }
    : { ...DEFAULT_SECONDS };
};

const formatSeconds = (seconds) => {
  if (!seconds) return '5-15';
  if (seconds.mode === 'values') return (seconds.values || []).join(',');
  return `${seconds.min || 5}-${seconds.max || 15}`;
};

const ruleToDraft = (rule) => ({
  id: rule.id || '',
  scope: rule.scope === 'model' ? 'model' : 'channel',
  channels: Array.isArray(rule.channels) ? rule.channels : [],
  model: rule.model || '',
  enabled: rule.enabled !== false,
  useDefaults: false,
  secondsText: formatSeconds(rule.seconds),
  resolutionsText: (rule.resolutions || DEFAULT_RESOLUTIONS).join(','),
  aspectRatiosText: (rule.aspect_ratios || DEFAULT_ASPECT_RATIOS).join(','),
});

const isDefaultRule = (rule) =>
  formatSeconds(rule.seconds) === '5-15' &&
  JSON.stringify(rule.resolutions || []) === JSON.stringify(DEFAULT_RESOLUTIONS) &&
  JSON.stringify(rule.aspect_ratios || []) ===
    JSON.stringify(DEFAULT_ASPECT_RATIOS);

const scopeLabel = (rule, t) => {
  if (rule.scope === 'channel') {
    return t('渠道 {{channels}}（全部模型）', {
      channels: (rule.channels || []).map((id) => `#${id}`).join('、'),
    });
  }
  return t('模型 {{model}}', { model: rule.model });
};

const channelLabel = (rule, t) => {
  if (rule.scope === 'channel') {
    return (rule.channels || []).map((id) => `#${id}`).join('、');
  }
  if (!rule.channels || rule.channels.length === 0) return t('全部渠道');
  return rule.channels.map((id) => `#${id}`).join('、');
};

export default function SettingsTaskValidation({ options, refresh }) {
  const { t } = useTranslation();
  const [rules, setRules] = useState([]);
  const [channels, setChannels] = useState([]);
  const [models, setModels] = useState([]);
  const [visible, setVisible] = useState(false);
  const [saving, setSaving] = useState(false);
  const [draft, setDraft] = useState(emptyDraft);

  useEffect(() => {
    setRules(parseRules(options?.[KEY]));
  }, [options]);

  useEffect(() => {
    const loadOptions = async () => {
      try {
        const [channelRes, modelRes] = await Promise.all([
          API.get('/api/channel/?p=0&page_size=1000'),
          API.get('/api/channel/models_enabled'),
        ]);
        if (channelRes?.data?.success) {
          const payload = channelRes.data.data;
          const items = Array.isArray(payload) ? payload : payload?.items || [];
          setChannels(
            items
              .map((item) => ({
                value: Number(item.id),
                label: `#${item.id} ${item.name || ''}`.trim(),
              }))
              .filter((item) => item.value > 0),
          );
        }
        if (modelRes?.data?.success) {
          setModels(Array.isArray(modelRes.data.data) ? modelRes.data.data : []);
        }
      } catch (error) {
        console.error('load task validation options failed', error);
      }
    };
    loadOptions();
  }, []);

  const channelOptions = useMemo(
    () => channels.map((item) => ({ label: item.label, value: item.value })),
    [channels],
  );

  const persist = async (nextRules) => {
    setSaving(true);
    try {
      const res = await API.put('/api/option/', {
        key: KEY,
        value: JSON.stringify(nextRules),
      });
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || t('保存失败，请重试'));
      }
      setRules(nextRules);
      showSuccess(t('保存成功'));
      if (refresh) await refresh();
    } catch (error) {
      showError(error.message || t('保存失败，请重试'));
      throw error;
    } finally {
      setSaving(false);
    }
  };

  const openAdd = () => {
    setDraft(emptyDraft());
    setVisible(true);
  };

  const openEdit = (rule) => {
    const next = ruleToDraft(rule);
    next.useDefaults = isDefaultRule(rule);
    setDraft(next);
    setVisible(true);
  };

  const handleSave = async () => {
    if (draft.scope === 'channel' && draft.channels.length === 0) {
      showError(t('请选择至少一个渠道'));
      return;
    }
    if (draft.scope === 'model' && !draft.model.trim()) {
      showError(t('请选择或输入模型名称'));
      return;
    }

    const rule = {
      id: draft.id || `rule-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
      scope: draft.scope,
      channels: (draft.channels || []).map((id) => Number(id)).filter((id) => id > 0),
      model: draft.scope === 'model' ? draft.model.trim() : '',
      enabled: Boolean(draft.enabled),
      required: DEFAULT_REQUIRED,
      seconds: draft.useDefaults
        ? { ...DEFAULT_SECONDS }
        : parseSeconds(draft.secondsText),
      resolutions: draft.useDefaults
        ? [...DEFAULT_RESOLUTIONS]
        : parseCommaList(draft.resolutionsText),
      aspect_ratios: draft.useDefaults
        ? [...DEFAULT_ASPECT_RATIOS]
        : parseCommaList(draft.aspectRatiosText),
    };

    const nextRules = draft.id
      ? rules.map((item) => (item.id === draft.id ? rule : item))
      : [...rules, rule];
    try {
      await persist(nextRules);
      setVisible(false);
    } catch {
      // persist already shows the error
    }
  };

  const handleDelete = async (rule) => {
    const nextRules = rules.filter((item) => item.id !== rule.id);
    try {
      await persist(nextRules);
    } catch {
      // persist already shows the error
    }
  };

  const handleToggle = async (rule, checked) => {
    const nextRules = rules.map((item) =>
      item.id === rule.id ? { ...item, enabled: checked } : item,
    );
    try {
      await persist(nextRules);
    } catch {
      // persist already shows the error
    }
  };

  const columns = [
    {
      title: t('规则范围'),
      dataIndex: 'scope',
      render: (_, rule) => (
        <Space vertical spacing='tight'>
          <Text strong>{scopeLabel(rule, t)}</Text>
          <Text type='tertiary' size='small'>
            {channelLabel(rule, t)}
          </Text>
        </Space>
      ),
    },
    {
      title: t('状态'),
      dataIndex: 'enabled',
      width: 80,
      render: (_, rule) => (
        <Switch
          checked={rule.enabled !== false}
          onChange={(checked) => handleToggle(rule, checked)}
        />
      ),
    },
    {
      title: t('秒数'),
      dataIndex: 'seconds',
      render: (_, rule) => formatSeconds(rule.seconds),
    },
    {
      title: t('分辨率'),
      dataIndex: 'resolutions',
      render: (_, rule) => (rule.resolutions || []).join('、') || '-',
    },
    {
      title: t('比例'),
      dataIndex: 'aspect_ratios',
      render: (_, rule) => (rule.aspect_ratios || []).join('、') || '-',
    },
    {
      title: t('操作'),
      dataIndex: 'action',
      width: 120,
      render: (_, rule) => (
        <Space>
          <Button
            size='small'
            icon={<IconEdit />}
            onClick={() => openEdit(rule)}
          />
          <Button
            size='small'
            type='danger'
            icon={<IconDelete />}
            onClick={() => handleDelete(rule)}
          />
        </Space>
      ),
    },
  ];

  return (
    <div>
      <div className='flex items-start justify-between gap-4 mb-4'>
        <div>
          <div className='font-medium text-gray-800'>{t('视频任务参数强校验')}</div>
          <div className='text-xs text-gray-500 mt-1'>
            {t(
              '只有添加了规则的模型或渠道才强制校验；未添加的模型保持原样。优先级：渠道+模型 > 整个渠道 > 模型全局。',
            )}
          </div>
        </div>
        <Button type='primary' icon={<IconPlus />} onClick={openAdd}>
          {t('添加规则')}
        </Button>
      </div>

      <Table
        columns={columns}
        dataSource={rules}
        rowKey={(rule, index) => rule.id || String(index)}
        pagination={false}
        empty={t('暂无强校验规则')}
      />

      <Modal
        title={draft.id ? t('编辑强校验规则') : t('添加强校验规则')}
        visible={visible}
        onCancel={() => setVisible(false)}
        onOk={handleSave}
        okButtonProps={{ loading: saving }}
        width={640}
      >
        <RadioGroup
          value={draft.scope}
          onChange={(event) =>
            setDraft((prev) => ({ ...prev, scope: event.target.value }))
          }
          style={{ marginBottom: 16 }}
        >
          <Radio value='channel'>{t('整个渠道')}</Radio>
          <Radio value='model'>{t('指定模型')}</Radio>
        </RadioGroup>

        <div className='mb-3'>
          <div className='mb-1 text-sm text-gray-700'>{t('渠道')}</div>
          <Select
            multiple
            filter
            value={draft.channels}
            optionList={channelOptions}
            placeholder={t('选择渠道（可多选）')}
            onChange={(value) =>
              setDraft((prev) => ({ ...prev, channels: value }))
            }
            style={{ width: '100%' }}
          />
          <div className='mt-1 text-xs text-gray-500'>
            {draft.scope === 'channel'
              ? t('该渠道下所有模型都会按此规则校验，包括以后新增的模型。')
              : t('留空表示全部渠道。')}
          </div>
        </div>

        {draft.scope === 'model' ? (
          <div className='mb-3'>
            <div className='mb-1 text-sm text-gray-700'>{t('模型')}</div>
            <AutoComplete
              value={draft.model}
              data={models}
              placeholder={t('搜索并选择模型')}
              onChange={(value) =>
                setDraft((prev) => ({ ...prev, model: value }))
              }
              style={{ width: '100%' }}
            />
          </div>
        ) : null}

        <div className='flex items-center justify-between mb-3'>
          <div>
            <div className='text-sm text-gray-700'>{t('使用默认规则')}</div>
            <div className='text-xs text-gray-500 mt-1'>
              {t('默认要求 model、seconds、resolution、prompt、aspect_ratio，秒数 5–15 秒。')}
            </div>
          </div>
          <Switch
            checked={draft.useDefaults}
            onChange={(checked) =>
              setDraft((prev) => ({ ...prev, useDefaults: checked }))
            }
          />
        </div>

        {!draft.useDefaults ? (
          <Row gutter={12}>
            <Col span={8}>
              <div className='mb-1 text-sm text-gray-700'>{t('秒数')}</div>
              <Input
                value={draft.secondsText}
                placeholder='5-15 或 5,10,15'
                onChange={(value) =>
                  setDraft((prev) => ({ ...prev, secondsText: value }))
                }
              />
            </Col>
            <Col span={8}>
              <div className='mb-1 text-sm text-gray-700'>{t('分辨率')}</div>
              <Input
                value={draft.resolutionsText}
                placeholder='480p,720p,768p'
                onChange={(value) =>
                  setDraft((prev) => ({ ...prev, resolutionsText: value }))
                }
              />
            </Col>
            <Col span={8}>
              <div className='mb-1 text-sm text-gray-700'>{t('比例')}</div>
              <Input
                value={draft.aspectRatiosText}
                placeholder='16:9,9:16'
                onChange={(value) =>
                  setDraft((prev) => ({ ...prev, aspectRatiosText: value }))
                }
              />
            </Col>
          </Row>
        ) : null}
      </Modal>
    </div>
  );
}
