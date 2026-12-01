import type { ClientRuntime } from '../context.ts';
import type { FlywheelSnapshot, FlywheelStore } from '../store.ts';
import type { Translate } from '../types.ts';
import { DeliveryHandoffCard } from './DeliveryHandoffCard.tsx';

export function DeliveryTrack({
  snap,
  store,
  t,
  runtime,
}: {
  snap: FlywheelSnapshot;
  store: FlywheelStore;
  t: Translate;
  runtime?: ClientRuntime;
}) {
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="flywheel-delivery-track">
      <DeliveryHandoffCard snap={snap} store={store} t={t} runtime={runtime} />
    </div>
  );
}
