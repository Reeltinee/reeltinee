// One set of questions for Recordings, the guide and the player. Keep is
// always first, so a second press of Enter never approves a removal.
import { useState } from 'preact/hooks';
import type { Recording, RecordingSeries } from '../api/types';
import { ChoiceDialog } from './ChoiceDialog';

const questions = {
  'Cancel recording': {
    title: 'Cancel this recording?',
    detail: (name: string) => `${name} won't be recorded.`,
    safe: 'Keep',
  },
  'Stop recording': {
    title: 'Stop this recording?',
    detail: (name: string) => `What's recorded so far of ${name} is kept. The rest won't be recorded.`,
    safe: 'Keep recording',
  },
  'Stop and delete': {
    title: 'Stop and delete this recording?',
    detail: (name: string) => `What's recorded so far of ${name} is deleted. This can't be undone.`,
    safe: 'Keep recording',
  },
  'Delete recording': {
    title: 'Delete this recording?',
    detail: (name: string) => `${name} is deleted. This can't be undone.`,
    safe: 'Keep',
  },
  'Cancel rule': {
    title: 'Cancel recording rule?',
    detail: (name: string) => `Upcoming recordings of ${name} will be canceled. Episodes already recorded stay.`,
    safe: 'Keep rule',
  },
};

export function removalAction(state: Recording['state']) {
  if (state === 'scheduled') return 'Cancel recording';
  if (state === 'recording') return 'Stop and delete';
  return 'Delete recording';
}

type Request = {
  action: keyof typeof questions;
  name: string;
  entry?: Recording | RecordingSeries;
  run: () => void;
};

export function useDVRConfirmation() {
  const [request, ask] = useState<Request>();
  if (!request) return { ask, dialog: null };
  const { action, name, entry, run } = request;
  const { title, detail, safe } = questions[action];
  const prefix = entry && !entry.mine
    ? `${entry.owner?.username ?? 'Another member'} scheduled this. This change affects everyone. `
    : '';
  const dismiss = () => ask(undefined);
  const dialog = (
    <ChoiceDialog
      title={title}
      description={prefix + detail(name)}
      primary={safe}
      secondary={action}
      onPrimary={dismiss}
      onSecondary={() => {
        dismiss();
        run();
      }}
    />
  );
  return { ask, dialog };
}
