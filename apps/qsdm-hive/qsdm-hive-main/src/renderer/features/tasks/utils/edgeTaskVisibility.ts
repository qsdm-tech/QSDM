import { isQsdmEdgeWorkerSystemTaskId } from 'config/qsdmSystemTasks';

type EdgeTask = {
  publicKey: string;
  minimumStakeAmount: number;
  stakeList?: Record<string, number>;
};

// The Edge Worker tasks need a stake. A wallet that cannot pay it has nothing
// to start there, so Available Tasks leaves them out; a new user then sees the
// miner, which needs none. They stay visible when the balance is not known,
// when this wallet already staked on them, and when the user searches.
export const shouldHideUnaffordableEdgeTask = ({
  task,
  walletBalance,
  walletAddress,
  nativeFeeReserve,
  isSearching,
}: {
  task: EdgeTask;
  walletBalance?: number;
  walletAddress?: string;
  nativeFeeReserve: number;
  isSearching: boolean;
}) => {
  if (isSearching || walletBalance === undefined) return false;
  if (!isQsdmEdgeWorkerSystemTaskId(task.publicKey)) return false;
  const owner = walletAddress?.toLowerCase();
  const alreadyStaked = Object.entries(task.stakeList || {}).some(
    ([address, stake]) => address.toLowerCase() === owner && Number(stake) > 0
  );
  return (
    !alreadyStaked && walletBalance < task.minimumStakeAmount + nativeFeeReserve
  );
};
