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

import React, { useEffect, useState } from 'react';
import { Card, Spin } from '@douyinfe/semi-ui';
import SettingsLogPayload from '../../pages/Setting/Operation/SettingsLogPayload';
import { API, showError, toBoolean } from '../../helpers';

const LogPayloadSetting = () => {
  const [inputs, setInputs] = useState({
    'log_payload_setting.enabled': false,
    'log_payload_setting.mode': 'always',
    'log_payload_setting.sample_percent': 100,
    'log_payload_setting.models': '',
    'log_payload_setting.user_visible_models': '',
    'log_payload_setting.retention_hours': 168,
    'log_payload_setting.max_input_bytes': 131072,
    'log_payload_setting.max_output_bytes': 131072,
    'log_payload_setting.max_total_mb': 2048,
    'log_payload_setting.redact_base64': true,
    'log_payload_setting.input_root_only': false,
  });

  const [loading, setLoading] = useState(false);

  const getOptions = async () => {
    const res = await API.get('/api/option/');
    const { success, message, data } = res.data;
    if (success) {
      const newInputs = { ...inputs };
      data.forEach((item) => {
        if (!Object.prototype.hasOwnProperty.call(inputs, item.key)) {
          return;
        }
        if (typeof inputs[item.key] === 'boolean') {
          newInputs[item.key] = toBoolean(item.value);
        } else {
          newInputs[item.key] = item.value;
        }
      });
      setInputs(newInputs);
    } else {
      showError(message);
    }
  };

  async function onRefresh() {
    try {
      setLoading(true);
      await getOptions();
    } catch (error) {
      showError('刷新失败');
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    onRefresh();
  }, []);

  return (
    <>
      <Spin spinning={loading} size='large'>
        <Card style={{ marginTop: '10px' }}>
          <SettingsLogPayload options={inputs} refresh={onRefresh} />
        </Card>
      </Spin>
    </>
  );
};

export default LogPayloadSetting;
