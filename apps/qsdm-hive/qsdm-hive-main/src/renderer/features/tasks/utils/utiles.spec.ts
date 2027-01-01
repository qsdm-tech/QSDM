import { Task } from 'renderer/types';

import { getTaskMessage, getTooltipContent } from './utils';

describe('getTaskMessage', () => {
  it('should return a message when the task is delisted and stopped', () => {
    const params = {
      taskIsDelistedAndStopped: true,
      task: { isWhitelisted: true, isActive: false } as Task,
      isBountyEmpty: false,
      myStakeInCell: 0,
      isRunning: false,
      minStake: 10,
      isPrivate: false,
      isBonusTask: false,
    };

    expect(getTaskMessage(params)).toBe(
      "This task has been delisted, but don't worry! Your tokens are safe and will be ready to unstake after 3 rounds."
    );
  });

  it('should return a message when the task is not whitelisted and is private', () => {
    const params = {
      taskIsDelistedAndStopped: false,
      task: { isWhitelisted: false } as Task,
      isBountyEmpty: false,
      myStakeInCell: 0,
      isRunning: false,
      minStake: 10,
      isPrivate: true,
      isBonusTask: false,
    };

    expect(getTaskMessage(params)).toBe(
      'You need to stake at least 10 CELL on this task to run it.'
    );
  });

  it('should return a message when the bounty is empty', () => {
    const params = {
      taskIsDelistedAndStopped: false,
      task: { isWhitelisted: true } as Task,
      isBountyEmpty: true,
      myStakeInCell: 0,
      isRunning: false,
      minStake: 10,
      isPrivate: false,
      isBonusTask: false,
    };

    expect(getTaskMessage(params)).toBe(
      'This task is inactive because the bounty is empty. The creator needs to refill the bounty before you can run it again.'
    );
  });

  it('should return a start task message when there is a stake and task is not running', () => {
    const params = {
      taskIsDelistedAndStopped: false,
      task: { isWhitelisted: true } as Task,
      isBountyEmpty: false,
      myStakeInCell: 10,
      isRunning: false,
      minStake: 10,
      isPrivate: false,
      isBonusTask: false,
    };

    expect(getTaskMessage(params)).toBe('Start task');
  });

  it('should return a stop task message when there is a stake and task is running', () => {
    const params = {
      taskIsDelistedAndStopped: false,
      task: { isWhitelisted: true } as Task,
      isBountyEmpty: false,
      myStakeInCell: 10,
      isRunning: true,
      minStake: 10,
      isPrivate: false,
      isBonusTask: false,
    };

    expect(getTaskMessage(params)).toBe('Stop task');
  });

  it('should return a message to stake more when there is no stake', () => {
    const params = {
      taskIsDelistedAndStopped: false,
      task: { isWhitelisted: true } as Task,
      isBountyEmpty: false,
      myStakeInCell: 0,
      isRunning: false,
      minStake: 10,
      isPrivate: false,
      isBonusTask: false,
    };

    expect(getTaskMessage(params)).toBe(
      'You need to stake at least 10 CELL on this task to run it.'
    );
  });
});

describe('getTooltipContent', () => {
  it('never asks for a stake on a task that needs none', () => {
    expect(getTooltipContent({ needsNoStake: true, minStake: 0 })).toBe(
      'Start task'
    );
    expect(getTooltipContent({ needsNoStake: true, isRunning: true })).toBe(
      'Stop task'
    );
  });

  it('still asks for the stake of every other task', () => {
    expect(getTooltipContent({ minStake: 1 })).toBe(
      'You need to stake at least 1 CELL on this task to run it.'
    );
  });
});
