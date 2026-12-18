import React, { useEffect, useState } from 'react';
import { SelectableValue } from '@grafana/data';
import { Button, InlineField, InlineFieldRow, Input, Select } from '@grafana/ui';
import { DashboardSearchHit, searchClassicDashboards } from '../../services/dashboardService';

interface Props {
  selectedUid: string;
  loading: boolean;
  onSelectUid: (uid: string) => void;
  onInspect: (uid: string) => void;
}

export const DashboardSelector: React.FC<Props> = ({
  selectedUid,
  loading,
  onSelectUid,
  onInspect,
}) => {
  const [hits, setHits] = useState<DashboardSearchHit[]>([]);

  useEffect(() => {
    let active = true;
    searchClassicDashboards()
      .then((res) => {
        if (active) {
          setHits(res);
        }
      })
      .catch(() => {
        // Manual UID input still works if /api/search is restricted.
      });
    return () => {
      active = false;
    };
  }, []);

  const options: Array<SelectableValue<string>> = hits.map((h) => ({
    label: h.folderTitle ? `${h.folderTitle} / ${h.title} (${h.uid})` : `${h.title} (${h.uid})`,
    value: h.uid,
  }));

  return (
    <InlineFieldRow>
      <InlineField label="Test Dashboard" grow>
        <Select
          options={options}
          value={options.find((o) => o.value === selectedUid) ?? null}
          placeholder="Pick a dashboard or enter UID..."
          onChange={(v) => {
            if (v.value) {
              onSelectUid(v.value);
            }
          }}
        />
      </InlineField>
      <InlineField label="UID">
        <Input
          width={28}
          value={selectedUid}
          placeholder="dashboard-uid"
          onChange={(e) => onSelectUid(e.currentTarget.value)}
        />
      </InlineField>
      <Button
        variant="primary"
        disabled={!selectedUid.trim() || loading}
        onClick={() => onInspect(selectedUid.trim())}
      >
        {loading ? 'Loading...' : 'Inspect Dashboard'}
      </Button>
    </InlineFieldRow>
  );
};
