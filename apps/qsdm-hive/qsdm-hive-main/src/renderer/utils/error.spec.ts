import { ErrorType } from 'models';

import { getTaskStartFailureReason } from './error';

const ipcError = (detailed: string) =>
  `Error invoking remote method 'START_TASK': Error: ${JSON.stringify({
    detailed,
    type: ErrorType.TASK_START,
  })}`;

describe('getTaskStartFailureReason', () => {
  it('shows only the plain first line of a miner that did not start', () => {
    expect(
      getTaskStartFailureReason(
        ipcError(
          'Your NVIDIA driver is too old. Install the newest driver.\n\nDetails: QSDM Miner exited during startup with code 4'
        )
      )
    ).toBe('Your NVIDIA driver is too old. Install the newest driver.');
  });

  it('shows a plain error as it is, and nothing when there is none', () => {
    expect(getTaskStartFailureReason('Account balance is still loading')).toBe(
      'Account balance is still loading'
    );
    expect(getTaskStartFailureReason(null)).toBeUndefined();
    expect(getTaskStartFailureReason('{"type": broken')).toBeUndefined();
  });
});
