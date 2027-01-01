import {
  QSDM_EDGE_WORKER_GPU_SYSTEM_TASK_ID,
  QSDM_EDGE_WORKER_RAM_SYSTEM_TASK_ID,
  QSDM_EDGE_WORKER_SYSTEM_TASK_ID,
  QSDM_MINER_SYSTEM_TASK_ID,
  QSDM_POOL_MINER_SYSTEM_TASK_ID,
  QSDM_SKYFANG_LINK_SYSTEM_TASK_ID,
} from 'config/qsdmSystemTasks';

import { shouldHideUnaffordableEdgeTask } from './edgeTaskVisibility';

const CELL = 1_000_000_000;
const edgeTask = (publicKey: string, stakeList = {}) => ({
  publicKey,
  minimumStakeAmount: CELL,
  stakeList,
});
const base = {
  walletBalance: 0,
  walletAddress: 'ab12',
  nativeFeeReserve: CELL / 10,
  isSearching: false,
};

describe('shouldHideUnaffordableEdgeTask', () => {
  it.each([
    QSDM_EDGE_WORKER_SYSTEM_TASK_ID,
    QSDM_EDGE_WORKER_GPU_SYSTEM_TASK_ID,
    QSDM_EDGE_WORKER_RAM_SYSTEM_TASK_ID,
  ])('hides %s from a wallet that cannot pay its stake', (taskId) => {
    const task = edgeTask(taskId);
    expect(shouldHideUnaffordableEdgeTask({ ...base, task })).toBe(true);
    expect(
      shouldHideUnaffordableEdgeTask({ ...base, task, walletBalance: CELL })
    ).toBe(true);
    // The same amount the Start button asks for: the stake and the fee reserve.
    expect(
      shouldHideUnaffordableEdgeTask({
        ...base,
        task,
        walletBalance: CELL + CELL / 10,
      })
    ).toBe(false);
  });

  it.each([
    QSDM_MINER_SYSTEM_TASK_ID,
    QSDM_POOL_MINER_SYSTEM_TASK_ID,
    QSDM_SKYFANG_LINK_SYSTEM_TASK_ID,
    'some-other-task',
  ])('never hides %s', (taskId) => {
    expect(
      shouldHideUnaffordableEdgeTask({ ...base, task: edgeTask(taskId) })
    ).toBe(false);
  });

  it('keeps them when the balance is unknown, staked already or searched for', () => {
    const task = edgeTask(QSDM_EDGE_WORKER_SYSTEM_TASK_ID);
    expect(
      shouldHideUnaffordableEdgeTask({
        ...base,
        task,
        walletBalance: undefined,
      })
    ).toBe(false);
    expect(
      shouldHideUnaffordableEdgeTask({ ...base, task, isSearching: true })
    ).toBe(false);
    expect(
      shouldHideUnaffordableEdgeTask({
        ...base,
        task: edgeTask(QSDM_EDGE_WORKER_SYSTEM_TASK_ID, { AB12: CELL }),
      })
    ).toBe(false);
    expect(
      shouldHideUnaffordableEdgeTask({
        ...base,
        task: edgeTask(QSDM_EDGE_WORKER_SYSTEM_TASK_ID, { cd34: CELL }),
      })
    ).toBe(true);
  });
});
