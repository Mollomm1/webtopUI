import { RefreshCw } from 'lucide-react';
import { useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { qk } from '@/api/keys';
import { PageHeader } from '@/components/PageHeader';
import { Button } from '@/components/ui/button';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { LiveSessionsTable } from './sessions/LiveSessionsTable';
import { SessionHistoryTable } from './sessions/SessionHistoryTable';

export function AdminSessionsPage() {
  const qc = useQueryClient();
  const [tab, setTab] = useState('live');
  const [refreshing, setRefreshing] = useState(false);

  const refresh = () => {
    setRefreshing(true);
    void qc.invalidateQueries({ queryKey: qk.admin.sessions }).finally(() => setRefreshing(false));
  };

  return (
    <div>
      <PageHeader
        title="Sessions"
        description={
          tab === 'live'
            ? 'Every current session, for all users. Refreshes every 5 seconds.'
            : 'Past and current sessions, newest first.'
        }
        actions={
          <Button variant="outline" onClick={refresh} loading={refreshing}>
            {!refreshing && <RefreshCw aria-hidden />}
            Refresh
          </Button>
        }
      />
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          <TabsTrigger value="live" data-testid="tab-live">
            Live
          </TabsTrigger>
          <TabsTrigger value="history" data-testid="tab-history">
            History
          </TabsTrigger>
        </TabsList>
        <TabsContent value="live">
          <LiveSessionsTable />
        </TabsContent>
        <TabsContent value="history">
          <SessionHistoryTable />
        </TabsContent>
      </Tabs>
    </div>
  );
}
