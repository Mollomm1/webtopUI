import { Link } from '@tanstack/react-router';
import { ExternalLink, Play } from 'lucide-react';
import { useState } from 'react';
import type { Recording } from '@/api/types';
import { Button, buttonVariants } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { formatBytes, formatDateTime } from '@/lib/utils';
import {
  formatClock,
  RecordingDownloadButton,
  RecordingPlayerDialog,
  RecordingStatusBadge,
} from '../recordings/recordingUi';

/** The session's recording segments (AdminSessionDetail.recordings, filled for recordings.view). */
export function SessionRecordingsCard({ recordings, recorded }: { recordings: Recording[]; recorded: boolean }) {
  const [playing, setPlaying] = useState<Recording | null>(null);
  const sorted = [...recordings].sort((a, b) => a.seq - b.seq);
  return (
    <Card data-testid="session-recordings">
      <CardHeader>
        <CardTitle>Recordings</CardTitle>
        <CardDescription>
          {recorded ? 'This session is recorded.' : 'This session is not recorded.'} Video only, no sound; playback and
          downloads are audited.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Segment</TableHead>
              <TableHead>Started</TableHead>
              <TableHead className="text-right">Duration</TableHead>
              <TableHead className="text-right">Size</TableHead>
              <TableHead>Status</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {sorted.length === 0 && (
              <TableEmpty colSpan={6}>{recorded ? 'No segment yet.' : 'No recordings.'}</TableEmpty>
            )}
            {sorted.map((r) => (
              <TableRow key={r.id} data-testid="session-recording-row" data-id={r.id} data-status={r.status}>
                <TableCell className="tabular-nums">#{r.seq}</TableCell>
                <TableCell className="whitespace-nowrap">{formatDateTime(r.started_at)}</TableCell>
                <TableCell className="text-right tabular-nums">{r.duration_ms > 0 ? formatClock(r.duration_ms) : '—'}</TableCell>
                <TableCell className="text-right tabular-nums">{r.size_bytes > 0 ? formatBytes(r.size_bytes) : '—'}</TableCell>
                <TableCell>
                  <RecordingStatusBadge status={r.status} title={r.error || undefined} />
                </TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={r.status !== 'available'}
                      onClick={() => setPlaying(r)}
                      data-testid="session-recording-play"
                    >
                      <Play aria-hidden />
                      Play
                    </Button>
                    <RecordingDownloadButton recording={r} size="sm" />
                    <Link
                      to="/admin/recordings/$recordingId"
                      params={{ recordingId: r.id }}
                      className={buttonVariants({ variant: 'ghost', size: 'icon-sm' })}
                      title="Open the recording"
                      aria-label={`Open segment ${r.seq}`}
                    >
                      <ExternalLink />
                    </Link>
                  </div>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </CardContent>
      <RecordingPlayerDialog recording={playing} onClose={() => setPlaying(null)} />
    </Card>
  );
}
