import React, { ChangeEvent, useMemo, useState } from 'react';
import toast from 'react-hot-toast';
import { useMutation, useQuery, useQueryClient } from 'react-query';

import NativeTokenLogo from 'assets/svgs/cell-coin-small.svg';
import { NATIVE_TOKEN_SYMBOL } from 'config/nativeToken';
import { QSDM_BRIDGE_CONFIG } from 'config/qsdm';
import {
  Button,
  CopyButton,
  ErrorMessage,
  LoadingSpinner,
} from 'renderer/components/ui';
import { useClipboard } from 'renderer/features/common/hooks';
import {
  createQsdmSignerWallet,
  enableQsdmSignerLegacyRecovery,
  exportQsdmSignerRecoveryWords,
  exportQsdmSignerWalletBackup,
  getQsdmCellAccount,
  getQsdmCoreStatus,
  getQsdmWalletProviderPermissions,
  importQsdmSignerWallet,
  openBrowserWindow,
  QueryKeys,
  revokeQsdmWalletProviderPermission,
  restoreQsdmSignerWallet,
  transferCellFromMainWallet,
  unlockQsdmSignerWallet,
} from 'renderer/services';
import { isValidWalletAddress } from 'renderer/utils';

import { QsdmWalletDialog } from './QsdmWalletDialog';
import { QsdmWalletHistory } from './QsdmWalletHistory';
import { QsdmWalletList } from './QsdmWalletList';

const formatAddress = (address?: string) => {
  if (!address) return 'Not configured';
  return address.length > 24
    ? `${address.slice(0, 12)}...${address.slice(-12)}`
    : address;
};

const getErrorMessage = (error: unknown) => {
  if (error instanceof Error) return error.message;
  return String(error);
};

const formatPath = (filePath?: string) => filePath || 'Not discovered';

const formatPermissionDate = (value: string) => {
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? 'Unknown' : parsed.toLocaleString();
};

const WALLET_PROVIDER_PERMISSIONS_QUERY_KEY = [
  'qsdm-wallet-provider-permissions',
];
const QSDM_ACCOUNT_URL = 'https://qsdm.tech/account/';

type WalletDialog = 'create' | 'restore' | 'import';

const CARD = 'rounded-lg border border-qsdm-border bg-black/20 p-3';
const LABEL =
  'text-[11px] font-semibold uppercase tracking-[0.08em] text-qsdm-muted';
const INPUT =
  'h-9 w-full rounded-lg border border-qsdm-border bg-black/25 px-3 font-mono text-sm text-white outline-none transition focus:border-qsdm-teal';
const GOLD =
  'border-qsdm-gold/60 bg-qsdm-gold text-qsdm-bg hover:border-qsdm-gold hover:brightness-105';
const OK_TEXT = 'pt-1 text-xs text-finnieEmerald-light break-all';

export function QsdmWalletPanel() {
  const queryClient = useQueryClient();
  const { copyToClipboard, copied } = useClipboard();
  const [recipient, setRecipient] = useState('');
  const [recipientIsValid, setRecipientIsValid] = useState(true);
  const [amount, setAmount] = useState('');
  const [keystoreJson, setKeystoreJson] = useState('');
  const [keystoreFileName, setKeystoreFileName] = useState('');
  const [passphrase, setPassphrase] = useState('');
  const [unlockPassphrase, setUnlockPassphrase] = useState('');
  // Create, Restore and Import each open in their own window over the page.
  const [dialog, setDialog] = useState<WalletDialog | null>(null);
  const [newPassphrase, setNewPassphrase] = useState('');
  const [confirmPassphrase, setConfirmPassphrase] = useState('');
  const [createMessage, setCreateMessage] = useState('');
  const [createdRecoveryWords, setCreatedRecoveryWords] = useState('');
  const [restoreRecoveryWords, setRestoreRecoveryWords] = useState('');
  const [restoreRecoveryType, setRestoreRecoveryType] = useState<
    'native' | 'legacy'
  >('native');
  const [restorePassphrase, setRestorePassphrase] = useState('');
  const [restoreConfirmPassphrase, setRestoreConfirmPassphrase] = useState('');
  const [restoreMessage, setRestoreMessage] = useState('');
  const [importMessage, setImportMessage] = useState('');
  const [unlockMessage, setUnlockMessage] = useState('');
  const [backupMessage, setBackupMessage] = useState('');
  // The passphrase field of Export Words or Enable Recovery shows only after that button is clicked.
  const [exportOpen, setExportOpen] = useState(false);
  const [enableOpen, setEnableOpen] = useState(false);
  const [recoveryExportPassphrase, setRecoveryExportPassphrase] = useState('');
  const [recoveryExportMessage, setRecoveryExportMessage] = useState('');
  const [legacyRecoveryPassphrase, setLegacyRecoveryPassphrase] = useState('');
  const [legacyRecoveryMessage, setLegacyRecoveryMessage] = useState('');
  const [transferMessage, setTransferMessage] = useState('');
  // With a wallet already in Hive, a new one is added beside it; it becomes active only when this is ticked.
  const [switchToNewWallet, setSwitchToNewWallet] = useState(false);

  const {
    data: coreStatus,
    isLoading: coreStatusLoading,
    error: coreStatusError,
  } = useQuery(
    [QueryKeys.QsdmCoreStatus, 'wallet-settings'],
    getQsdmCoreStatus,
    {
      refetchInterval: 15000,
    }
  );

  const {
    data: cellAccount,
    isLoading: cellAccountLoading,
    error: cellAccountError,
  } = useQuery(
    [QueryKeys.QsdmCellAccount, 'wallet-settings'],
    () => getQsdmCellAccount(),
    {
      refetchInterval: 15000,
    }
  );

  const {
    data: providerPermissions,
    isLoading: providerPermissionsLoading,
    error: providerPermissionsError,
  } = useQuery(
    WALLET_PROVIDER_PERMISSIONS_QUERY_KEY,
    getQsdmWalletProviderPermissions,
    { refetchInterval: 30000 }
  );

  const signer = coreStatus?.taskSigner;
  const address = cellAccount?.address || signer?.sender;
  const balance = cellAccount?.balance;
  const amountNumber = Number(amount);
  const canSend =
    !!address &&
    signer?.ready &&
    !!coreStatus?.canonicalSafety?.safe &&
    recipientIsValid &&
    !!recipient.trim() &&
    Number.isFinite(amountNumber) &&
    amountNumber > 0;

  const sendError = useMemo(() => {
    if (!recipient.trim() || recipientIsValid) return '';
    return 'Destination must be a QSDM hex address or a legacy base58 address';
  }, [recipient, recipientIsValid]);

  const canImportSigner = !!keystoreJson.trim() && !!passphrase;
  const canUnlockSigner = !!signer?.keystorePath && !!unlockPassphrase;
  const hasWallet = !!signer?.keystorePath;
  const isLocked = hasWallet && !signer?.ready;
  const makeActive = !hasWallet || switchToNewWallet;
  const addedMessage = (
    verb: string,
    result: { address: string; active?: boolean }
  ) =>
    result.active === false
      ? `${verb} ${formatAddress(
          result.address
        )} and added it to your wallets. Your active wallet is unchanged.`
      : `${verb} ${formatAddress(
          result.address
        )}. It is now your active wallet.`;
  const canCreateSigner =
    newPassphrase.length >= 12 && newPassphrase === confirmPassphrase;
  const canRestoreSigner =
    restoreRecoveryWords.trim().split(/\s+/).length === 24 &&
    restorePassphrase.length >= 12 &&
    restorePassphrase === restoreConfirmPassphrase;

  const {
    mutate: createSigner,
    isLoading: creatingSigner,
    error: createSignerError,
    reset: resetCreateSigner,
  } = useMutation(
    () => createQsdmSignerWallet({ passphrase: newPassphrase, makeActive }),
    {
      onSuccess: async (result) => {
        setNewPassphrase('');
        setConfirmPassphrase('');
        setCreatedRecoveryWords(result.recoveryWords || '');
        setCreateMessage(
          `${addedMessage(
            'Created',
            result
          )} Write down the 24 recovery words before leaving this screen.`
        );
        await refresh();
        await queryClient.invalidateQueries([QueryKeys.AccountBalance]);
        await queryClient.invalidateQueries([QueryKeys.MainAccountBalance]);
      },
    }
  );

  const {
    mutate: restoreSigner,
    isLoading: restoringSigner,
    error: restoreSignerError,
    reset: resetRestoreSigner,
  } = useMutation(
    () =>
      restoreQsdmSignerWallet({
        recoveryWords: restoreRecoveryWords,
        passphrase: restorePassphrase,
        recoveryType: restoreRecoveryType,
        makeActive,
      }),
    {
      onSuccess: async (result) => {
        setRestoreRecoveryWords('');
        setRestorePassphrase('');
        setRestoreConfirmPassphrase('');
        setRestoreMessage(addedMessage('Restored', result));
        setDialog(null);
        await refresh();
        await queryClient.invalidateQueries([QueryKeys.AccountBalance]);
        await queryClient.invalidateQueries([QueryKeys.MainAccountBalance]);
      },
    }
  );

  const {
    mutate: sendCell,
    isLoading: sending,
    error: transferError,
  } = useMutation(
    () =>
      transferCellFromMainWallet(
        '__qsdm_signer__',
        amountNumber,
        recipient.trim(),
        address
      ),
    {
      onMutate: () => {
        setTransferMessage('');
      },
      onSuccess: async (result) => {
        const sentAmount = amountNumber;
        const sentRecipient = recipient.trim();
        const txId =
          result && typeof result === 'object' && 'transaction_id' in result
            ? result.transaction_id
            : '';
        const isPending =
          result &&
          typeof result === 'object' &&
          (result.status === 'pending' || result.broadcast === 'block-pending');
        const message = isPending
          ? `Transfer submitted: ${sentAmount} ${NATIVE_TOKEN_SYMBOL} to ${formatAddress(
              sentRecipient
            )}. Awaiting block confirmation.`
          : `Transfer accepted: ${sentAmount} ${NATIVE_TOKEN_SYMBOL} to ${formatAddress(
              sentRecipient
            )}.`;
        const messageWithTxId = txId ? `${message} Tx: ${txId}` : message;
        setTransferMessage(messageWithTxId);
        toast.success(messageWithTxId);
        setRecipient('');
        setAmount('');
        // The send shows in Recent transactions right away, as Pending.
        refreshHistory();
        await queryClient.invalidateQueries([QueryKeys.QsdmCellAccount]);
        await queryClient.invalidateQueries([QueryKeys.AccountBalance]);
        await queryClient.invalidateQueries([QueryKeys.MainAccountBalance]);
      },
      onError: (error) => {
        toast.error(`CELL transfer failed: ${getErrorMessage(error)}`);
      },
    }
  );

  const {
    mutate: importSigner,
    isLoading: importingSigner,
    error: importSignerError,
    reset: resetImportSigner,
  } = useMutation(
    () =>
      importQsdmSignerWallet({
        keystoreJson,
        passphrase,
        makeActive,
      }),
    {
      onSuccess: async (result) => {
        setKeystoreJson('');
        setKeystoreFileName('');
        setPassphrase('');
        setImportMessage(addedMessage('Imported', result));
        setDialog(null);
        await refresh();
        await queryClient.invalidateQueries([QueryKeys.AccountBalance]);
        await queryClient.invalidateQueries([QueryKeys.MainAccountBalance]);
      },
    }
  );

  const {
    mutate: backupSigner,
    isLoading: backingUpSigner,
    error: backupSignerError,
  } = useMutation(exportQsdmSignerWalletBackup, {
    onSuccess: (result) => {
      if (!result.exported) {
        setBackupMessage('QSDM wallet backup was cancelled.');
        return;
      }
      setBackupMessage(
        `Backed up encrypted wallet JSON for ${formatAddress(
          result.address
        )}. Your passphrase is intentionally not copied beside it.`
      );
    },
  });

  const {
    mutate: exportRecoveryWords,
    isLoading: exportingRecoveryWords,
    error: exportRecoveryWordsError,
  } = useMutation(
    () =>
      exportQsdmSignerRecoveryWords({
        passphrase: recoveryExportPassphrase,
      }),
    {
      onSuccess: (result) => {
        setRecoveryExportPassphrase('');
        setExportOpen(false);
        setRecoveryExportMessage(
          result.exported
            ? `Saved QSDM Recovery Words to ${result.recoveryBackupPath}`
            : 'QSDM Recovery Words export was cancelled.'
        );
      },
    }
  );

  const {
    mutate: enableLegacyRecovery,
    isLoading: enablingLegacyRecovery,
    error: enableLegacyRecoveryError,
  } = useMutation(
    () =>
      enableQsdmSignerLegacyRecovery({
        passphrase: legacyRecoveryPassphrase,
      }),
    {
      onSuccess: async (result) => {
        setLegacyRecoveryPassphrase('');
        setEnableOpen(false);
        setLegacyRecoveryMessage(
          result.enabled
            ? `Recovery is now enabled for ${formatAddress(
                result.address
              )}. The wallet address did not change. Recovery Words were saved to ${
                result.recoveryBackupPath
              }.`
            : 'Recovery activation was cancelled.'
        );
        await refresh();
      },
    }
  );

  const {
    mutate: unlockSigner,
    isLoading: unlockingSigner,
    error: unlockSignerError,
  } = useMutation(
    () => unlockQsdmSignerWallet({ passphrase: unlockPassphrase }),
    {
      onSuccess: async (result) => {
        setUnlockPassphrase('');
        setUnlockMessage(`Unlocked ${formatAddress(result.address)}`);
        await refresh();
        await queryClient.invalidateQueries([QueryKeys.AccountBalance]);
        await queryClient.invalidateQueries([QueryKeys.MainAccountBalance]);
      },
    }
  );

  const {
    mutate: revokeProviderPermission,
    isLoading: revokingProviderPermission,
    error: revokeProviderPermissionError,
  } = useMutation(
    (origin: string) => revokeQsdmWalletProviderPermission({ origin }),
    {
      onSuccess: async (result) => {
        toast.success(
          result.revoked
            ? `Disconnected ${result.origin}`
            : `${result.origin} was already disconnected`
        );
        await queryClient.invalidateQueries(
          WALLET_PROVIDER_PERMISSIONS_QUERY_KEY
        );
      },
    }
  );

  const refreshHistory = () =>
    queryClient.invalidateQueries({
      queryKey: [QueryKeys.QsdmWalletHistory],
      refetchPage: (_page: unknown, index: number) => index === 0,
    });

  const refresh = async () => {
    await queryClient.invalidateQueries([QueryKeys.QsdmWalletList]);
    await queryClient.invalidateQueries([QueryKeys.QsdmCoreStatus]);
    await queryClient.invalidateQueries([QueryKeys.QsdmCellAccount]);
    refreshHistory();
  };

  const handleRecipientChange = async (
    event: ChangeEvent<HTMLInputElement>
  ) => {
    const { value } = event.target;
    setTransferMessage('');
    setRecipient(value);
    setRecipientIsValid(!value.trim() || (await isValidWalletAddress(value)));
  };

  const handleAmountChange = (event: ChangeEvent<HTMLInputElement>) => {
    setTransferMessage('');
    setAmount(event.target.value);
  };

  const handleKeystoreFileChange = async (
    event: ChangeEvent<HTMLInputElement>
  ) => {
    const file = event.target.files?.[0];
    setImportMessage('');

    if (!file) {
      setKeystoreJson('');
      setKeystoreFileName('');
      return;
    }

    const content = await file.text();
    setKeystoreJson(content);
    setKeystoreFileName(file.name);
  };

  const openDialog = (next: WalletDialog) => {
    setCreateMessage('');
    setRestoreMessage('');
    setImportMessage('');
    resetCreateSigner();
    resetRestoreSigner();
    resetImportSigner();
    setDialog(next);
  };
  const closeDialog = () => setDialog(null);

  const handleExportWords = () => {
    if (!exportOpen) {
      setEnableOpen(false);
      setRecoveryExportMessage('');
      setExportOpen(true);
      return;
    }
    exportRecoveryWords();
  };

  const handleEnableRecovery = () => {
    if (!enableOpen) {
      setExportOpen(false);
      setLegacyRecoveryMessage('');
      setEnableOpen(true);
      return;
    }
    enableLegacyRecovery();
  };

  const switchOption = hasWallet && (
    <div className="pb-3">
      <div className="text-xs text-finnieGray-secondary">
        This adds another wallet to Hive. Your current wallet and its files
        stay; switch between wallets any time in the Wallets list.
      </div>
      <label className="mt-2 flex items-center gap-2 text-xs text-white">
        <input
          type="checkbox"
          checked={switchToNewWallet}
          onChange={(event) => setSwitchToNewWallet(event.target.checked)}
          className="h-4 w-4 accent-finnieTeal-100"
        />
        <span>Switch to the new wallet now</span>
      </label>
    </div>
  );

  const providerCount = providerPermissions?.permissions.length || 0;

  return (
    <section
      data-testid="qsdm-wallet-panel"
      className="flex min-h-[640px] flex-1 flex-col gap-3 rounded-xl border border-qsdm-border bg-qsdm-panel p-4 shadow-qsdm-card"
    >
      {/* Top strip: who this wallet is and what it holds. */}
      <div className="flex flex-wrap items-center gap-x-8 gap-y-3 rounded-lg border border-qsdm-border bg-black/20 px-4 py-3">
        <div className="min-w-[220px] max-w-[380px]">
          <div className="text-xl font-semibold leading-7">QSDM Wallet</div>
          <div className="text-xs text-qsdm-text-2">
            Your QSDM account for Hive, CELL, tasks, and connected websites.
            {!signer?.ready
              ? ' Create or restore a wallet under Wallets.'
              : signer.recoveryEnabled
              ? ' This wallet can be restored with its 24 QSDM Recovery Words.'
              : ' This older wallet can enable 24-word recovery under Recovery and backup.'}
          </div>
        </div>
        <div className="min-w-0">
          <div className={LABEL}>Address</div>
          <div className="flex items-center gap-2 pt-1 font-mono text-sm font-medium">
            <span className="truncate">{formatAddress(address)}</span>
            {address && (
              <CopyButton
                onCopy={() => copyToClipboard(address)}
                isCopied={copied}
              />
            )}
          </div>
        </div>
        <div>
          <div className={LABEL}>Balance</div>
          <div className="flex items-center gap-2 pt-1 text-xl font-semibold">
            {cellAccountLoading ? (
              <LoadingSpinner />
            ) : (
              <>
                <NativeTokenLogo className="w-6 h-6 shrink-0" />
                <span className="font-mono font-medium">
                  {typeof balance === 'number' ? balance.toFixed(3) : '-'}
                </span>{' '}
                <span className="text-sm font-medium text-qsdm-muted">
                  {NATIVE_TOKEN_SYMBOL}
                </span>
              </>
            )}
          </div>
        </div>
        <div>
          <div className={LABEL}>Nonce</div>
          <div className="pt-1 font-mono text-xl font-medium">
            {cellAccountLoading ? '-' : cellAccount?.nextNonce ?? '-'}
          </div>
        </div>
        <div className="ml-auto flex items-center gap-3">
          <span
            className={`rounded-full px-3 py-1 text-xs ${
              signer?.ready
                ? 'border border-qsdm-success/40 bg-qsdm-success/10 text-qsdm-success'
                : 'border border-qsdm-warn/40 bg-qsdm-warn/10 text-qsdm-warn'
            }`}
          >
            {signer?.ready ? 'Signer ready' : 'Signer setup needed'}
          </span>
          <Button
            label="QSDM Account"
            onClick={() => openBrowserWindow(QSDM_ACCOUNT_URL)}
            className="h-9 w-36"
          />
          <Button label="Refresh" onClick={refresh} className="w-24 h-9" />
        </div>
      </div>

      <div className="grid min-h-0 flex-1 grid-cols-1 gap-3 lg:grid-cols-2">
        {/* Left: recovery and backup, sending, and recent transactions. */}
        <div className="flex min-h-0 flex-col gap-3">
          <div className={CARD}>
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <div className="text-base font-semibold">Recovery and backup</div>
              <div className="text-sm font-semibold">
                {!signer?.ready
                  ? 'Not configured'
                  : signer.recoveryEnabled
                  ? `${signer.recoveryWords || 24} QSDM Recovery Words${
                      signer.recoveryScheme === 'qsdm-legacy-wallet-recovery-v1'
                        ? ' (upgraded wallet)'
                        : ''
                    }`
                  : 'Legacy JSON + passphrase'}
              </div>
            </div>
            <div className="pt-1 text-xs text-finnieGray-secondary">
              {!signer?.ready
                ? 'Create a new recovery-enabled wallet or restore one under Wallets.'
                : signer.recoveryEnabled
                ? 'These words rebuild the same wallet. Keep the encrypted JSON too for routine backup.'
                : 'This wallet predates Recovery Words. Enable them once with the existing passphrase; its address, CELL, stakes, and task ownership will not change.'}
            </div>

            {isLocked && (
              <div className="mt-2 rounded-lg border border-qsdm-warn/40 bg-qsdm-warn/5 p-2">
                <div className="flex items-baseline gap-2">
                  <span className="text-sm font-semibold">
                    Unlock Existing Wallet
                  </span>
                  <label
                    className="text-xs text-finnieGray-secondary"
                    htmlFor="qsdm-unlock-passphrase"
                  >
                    Existing wallet passphrase
                  </label>
                </div>
                <div className="flex gap-2 pt-1">
                  <input
                    id="qsdm-unlock-passphrase"
                    value={unlockPassphrase}
                    onChange={(event) => {
                      setUnlockMessage('');
                      setUnlockPassphrase(event.target.value);
                    }}
                    onKeyDown={(event) => {
                      if (
                        event.key === 'Enter' &&
                        canUnlockSigner &&
                        !unlockingSigner
                      ) {
                        unlockSigner();
                      }
                    }}
                    type="password"
                    autoComplete="current-password"
                    className={INPUT}
                    placeholder="Passphrase for the wallet already on this device"
                  />
                  <Button
                    label="Unlock Wallet"
                    onClick={() => unlockSigner()}
                    disabled={!canUnlockSigner || unlockingSigner}
                    loading={unlockingSigner}
                    className={`h-9 w-36 shrink-0 ${GOLD}`}
                  />
                </div>
              </div>
            )}

            <div className="flex flex-wrap gap-2 pt-2">
              <Button
                label="Backup JSON"
                onClick={() => backupSigner()}
                disabled={!signer?.ready || backingUpSigner}
                loading={backingUpSigner}
                className={`h-9 w-32 ${GOLD}`}
              />
              <Button
                label="Export Words"
                onClick={handleExportWords}
                disabled={
                  !signer?.ready ||
                  !signer?.recoveryEnabled ||
                  (exportOpen && !recoveryExportPassphrase) ||
                  exportingRecoveryWords
                }
                loading={exportingRecoveryWords}
                className="h-9 w-32"
              />
              {signer?.ready && !signer.recoveryEnabled && (
                <Button
                  label="Enable Recovery"
                  onClick={handleEnableRecovery}
                  disabled={
                    (enableOpen && !legacyRecoveryPassphrase) ||
                    enablingLegacyRecovery
                  }
                  loading={enablingLegacyRecovery}
                  className={`h-9 w-40 ${GOLD}`}
                />
              )}
            </div>

            {exportOpen && signer?.recoveryEnabled && (
              <div className="flex items-center gap-2 pt-2">
                <input
                  value={recoveryExportPassphrase}
                  onChange={(event) => {
                    setRecoveryExportMessage('');
                    setRecoveryExportPassphrase(event.target.value);
                  }}
                  onKeyDown={(event) => {
                    if (
                      event.key === 'Enter' &&
                      recoveryExportPassphrase &&
                      !exportingRecoveryWords
                    ) {
                      exportRecoveryWords();
                    }
                  }}
                  type="password"
                  autoComplete="current-password"
                  aria-label="Wallet passphrase for recovery export"
                  placeholder="Passphrase to export words"
                  // The field appears because Export Words was clicked: it takes the focus.
                  // eslint-disable-next-line jsx-a11y/no-autofocus
                  autoFocus
                  className={`${INPUT} text-xs`}
                />
                <Button
                  label="Cancel"
                  onClick={() => {
                    setRecoveryExportPassphrase('');
                    setExportOpen(false);
                  }}
                  className="h-9 w-24 shrink-0"
                />
              </div>
            )}
            {enableOpen && signer?.ready && !signer.recoveryEnabled && (
              <div className="flex items-center gap-2 pt-2">
                <input
                  value={legacyRecoveryPassphrase}
                  onChange={(event) => {
                    setLegacyRecoveryMessage('');
                    setLegacyRecoveryPassphrase(event.target.value);
                  }}
                  onKeyDown={(event) => {
                    if (
                      event.key === 'Enter' &&
                      legacyRecoveryPassphrase &&
                      !enablingLegacyRecovery
                    ) {
                      enableLegacyRecovery();
                    }
                  }}
                  type="password"
                  autoComplete="current-password"
                  aria-label="Existing wallet passphrase for recovery activation"
                  placeholder="Existing wallet passphrase"
                  // The field appears because Enable Recovery was clicked: it takes the focus.
                  // eslint-disable-next-line jsx-a11y/no-autofocus
                  autoFocus
                  className={`${INPUT} text-xs`}
                />
                <Button
                  label="Cancel"
                  onClick={() => {
                    setLegacyRecoveryPassphrase('');
                    setEnableOpen(false);
                  }}
                  className="h-9 w-24 shrink-0"
                />
              </div>
            )}

            <div className="grid grid-cols-[auto_1fr] gap-x-2 pt-2 text-[11px] text-finnieGray-secondary">
              <span>Keystore JSON:</span>
              <span className="break-all font-mono">
                {formatPath(signer?.keystorePath)}
              </span>
              <span>Local Passphrase:</span>
              <span>
                {signer?.ready ? 'Managed by QSDM Hive' : 'Not configured'}
              </span>
            </div>

            <ErrorMessage
              error={
                unlockSignerError
                  ? `QSDM wallet unlock failed: ${getErrorMessage(
                      unlockSignerError
                    )}`
                  : null
              }
              className="pt-1"
            />
            {unlockMessage && <div className={OK_TEXT}>{unlockMessage}</div>}
            <ErrorMessage
              error={
                backupSignerError
                  ? `QSDM wallet backup failed: ${getErrorMessage(
                      backupSignerError
                    )}`
                  : null
              }
              className="pt-1"
            />
            {backupMessage && <div className={OK_TEXT}>{backupMessage}</div>}
            <ErrorMessage
              error={
                exportRecoveryWordsError
                  ? `QSDM recovery export failed: ${getErrorMessage(
                      exportRecoveryWordsError
                    )}`
                  : null
              }
              className="pt-1"
            />
            {recoveryExportMessage && (
              <div className={OK_TEXT}>{recoveryExportMessage}</div>
            )}
            <ErrorMessage
              error={
                enableLegacyRecoveryError
                  ? `QSDM recovery activation failed: ${getErrorMessage(
                      enableLegacyRecoveryError
                    )}`
                  : null
              }
              className="pt-1"
            />
            {legacyRecoveryMessage && (
              <div className={OK_TEXT}>{legacyRecoveryMessage}</div>
            )}
          </div>

          <div className={CARD}>
            <div className="text-base font-semibold">Transfer</div>
            <div className="grid grid-cols-1 gap-2 pt-1 md:grid-cols-[1fr_160px_130px]">
              <div>
                <label
                  className="text-xs text-finnieGray-secondary"
                  htmlFor="qsdm-recipient"
                >
                  Destination
                </label>
                <input
                  id="qsdm-recipient"
                  value={recipient}
                  onChange={handleRecipientChange}
                  className={`mt-1 ${INPUT} ${
                    sendError ? 'ring-1 ring-finnieRed' : ''
                  }`}
                  placeholder="QSDM wallet address"
                />
              </div>
              <div>
                <label
                  className="text-xs text-finnieGray-secondary"
                  htmlFor="qsdm-amount"
                >
                  Amount
                </label>
                <input
                  id="qsdm-amount"
                  value={amount}
                  onChange={handleAmountChange}
                  type="number"
                  min="0"
                  step="0.000000001"
                  className={`mt-1 ${INPUT}`}
                  placeholder="0.000"
                />
              </div>
              <div className="flex items-end">
                <Button
                  label="Send CELL"
                  onClick={() => sendCell()}
                  disabled={!canSend || sending}
                  loading={sending}
                  className={`h-9 w-full ${GOLD}`}
                />
              </div>
            </div>
            <ErrorMessage error={sendError || null} className="pt-1" />
            <ErrorMessage
              error={
                transferError
                  ? `CELL transfer failed: ${getErrorMessage(transferError)}`
                  : null
              }
              className="pt-1"
            />
            {transferMessage && (
              <div className={OK_TEXT}>{transferMessage}</div>
            )}
            <ErrorMessage
              error={
                coreStatusError || cellAccountError
                  ? `QSDM wallet status failed: ${getErrorMessage(
                      coreStatusError || cellAccountError
                    )}`
                  : null
              }
              className="pt-1"
            />
            {!coreStatusLoading && !signer?.ready && (
              <div className="pt-1 text-xs text-finnieOrange">
                {signer?.reason ||
                  'Configure the QSDM local signer before sending CELL.'}
              </div>
            )}
          </div>

          <QsdmWalletHistory
            address={address}
            className={`${CARD} min-h-[150px] flex-1`}
          />
        </div>

        {/* Right: the wallets in Hive and the websites connected to them. */}
        <div className="flex min-h-0 flex-col gap-3">
          <QsdmWalletList
            className="min-h-[200px] flex-[3_1_0%]"
            actions={
              <div
                className="flex flex-wrap gap-2"
                role="group"
                aria-label="Wallet setup"
              >
                <Button
                  label="Create New Wallet"
                  onClick={() => openDialog('create')}
                  className={`h-8 w-36 text-xs ${GOLD}`}
                />
                <Button
                  label="Restore with 24 Words"
                  onClick={() => openDialog('restore')}
                  className="h-8 w-40 text-xs"
                />
                <Button
                  label="Import Existing Wallet"
                  onClick={() => openDialog('import')}
                  className="h-8 w-40 text-xs"
                />
              </div>
            }
            footer={
              <>
                {createMessage && dialog !== 'create' && (
                  <div className={OK_TEXT}>{createMessage}</div>
                )}
                {restoreMessage && (
                  <div className={OK_TEXT}>{restoreMessage}</div>
                )}
                {importMessage && (
                  <div className={OK_TEXT}>{importMessage}</div>
                )}
              </>
            }
          />

          <div className={`${CARD} flex min-h-[150px] flex-[2_1_0%] flex-col`}>
            <div className="flex items-baseline justify-between gap-2">
              <div className="text-base font-semibold">Connected Sites</div>
              <span className="text-xs text-finnieGray-secondary">
                {providerCount} connected
              </span>
            </div>
            <div className="pt-1 text-xs text-finnieGray-secondary">
              Connect each website once with the QSDM Wallet extension. Hive
              remembers approved sites until you revoke them here. Your keystore
              and passphrase never leave Hive, and every signature or CELL
              transfer still requires your approval.
            </div>
            <div className="mt-2 min-h-[40px] flex-1 overflow-y-auto pr-1">
              {providerPermissionsLoading ? (
                <LoadingSpinner />
              ) : providerPermissions?.permissions.length ? (
                <div className="divide-y divide-qsdm-border">
                  {providerPermissions.permissions.map((permission) => {
                    const isActiveWallet =
                      permission.address.toLowerCase() ===
                      address?.toLowerCase();
                    return (
                      <div
                        key={`${permission.origin}:${permission.address}`}
                        data-testid="qsdm-connected-site-row"
                        className="flex items-center justify-between gap-3 py-1.5"
                      >
                        <div className="min-w-0">
                          <div className="truncate text-sm font-semibold">
                            {permission.origin}
                          </div>
                          <div className="text-[11px] text-finnieGray-secondary">
                            Wallet {formatAddress(permission.address)} | Last
                            used {formatPermissionDate(permission.lastUsedAt)}
                          </div>
                          {!isActiveWallet && (
                            <div className="text-[11px] text-finnieOrange">
                              This grant belongs to a different wallet and is
                              not active.
                            </div>
                          )}
                        </div>
                        <Button
                          label="Revoke"
                          onClick={() =>
                            revokeProviderPermission(permission.origin)
                          }
                          disabled={revokingProviderPermission}
                          className="h-8 w-20 shrink-0 text-xs"
                        />
                      </div>
                    );
                  })}
                </div>
              ) : (
                <div className="text-sm text-finnieGray-secondary">
                  No websites are connected to this wallet yet.
                </div>
              )}
            </div>
            <ErrorMessage
              error={
                providerPermissionsError || revokeProviderPermissionError
                  ? `Connected-site management failed: ${getErrorMessage(
                      providerPermissionsError || revokeProviderPermissionError
                    )}`
                  : null
              }
              className="pt-1"
            />
          </div>
        </div>
      </div>

      <div className="text-[11px] text-finnieGray-secondary">
        Core (
        {coreStatus?.coreConnectionMode ||
          QSDM_BRIDGE_CONFIG.coreConnectionMode}
        ): {coreStatus?.effectiveCoreApiUrl || QSDM_BRIDGE_CONFIG.coreApiUrl}
      </div>

      {dialog === 'create' && (
        <QsdmWalletDialog
          title="Create New Wallet"
          onClose={closeDialog}
          canClose={!createdRecoveryWords && !creatingSigner}
        >
          {!createdRecoveryWords && (
            <>
              {switchOption}
              <div className="grid grid-cols-1 gap-3 md:grid-cols-[1fr_1fr_170px]">
                <div>
                  <label
                    className="text-xs text-finnieGray-secondary"
                    htmlFor="qsdm-new-passphrase"
                  >
                    New passphrase
                  </label>
                  <input
                    id="qsdm-new-passphrase"
                    value={newPassphrase}
                    onChange={(event) => {
                      setCreateMessage('');
                      setNewPassphrase(event.target.value);
                    }}
                    type="password"
                    autoComplete="new-password"
                    className={`mt-1 ${INPUT}`}
                    placeholder="At least 12 characters"
                  />
                </div>
                <div>
                  <label
                    className="text-xs text-finnieGray-secondary"
                    htmlFor="qsdm-confirm-passphrase"
                  >
                    Confirm passphrase
                  </label>
                  <input
                    id="qsdm-confirm-passphrase"
                    value={confirmPassphrase}
                    onChange={(event) => {
                      setCreateMessage('');
                      setConfirmPassphrase(event.target.value);
                    }}
                    type="password"
                    autoComplete="new-password"
                    className={`mt-1 ${INPUT}`}
                  />
                </div>
                <div className="flex items-end">
                  <Button
                    label="Create Wallet"
                    onClick={() => createSigner()}
                    disabled={!canCreateSigner || creatingSigner}
                    loading={creatingSigner}
                    className={`h-9 w-full ${GOLD}`}
                  />
                </div>
              </div>
            </>
          )}
          <ErrorMessage
            error={
              createSignerError
                ? `QSDM wallet creation failed: ${getErrorMessage(
                    createSignerError
                  )}`
                : null
            }
            className="pt-2"
          />
          {createMessage && (
            <div className="text-sm text-finnieEmerald-light">
              {createMessage}
            </div>
          )}
          {createdRecoveryWords && (
            <div className="mt-3 rounded-lg border border-qsdm-warn/50 bg-qsdm-warn/5 p-4">
              <div className="text-base font-semibold">
                Write down these 24 QSDM Recovery Words
              </div>
              <div className="pt-1 text-xs text-finnieOrange">
                Anyone with these words controls this wallet. Store them offline
                and never send them to a website or support person.
              </div>
              <ol className="mt-3 grid grid-cols-2 gap-x-5 gap-y-1 md:grid-cols-4">
                {createdRecoveryWords.split(' ').map((word, index) => (
                  <li
                    key={`${word}-${index}`}
                    className="border-b border-qsdm-border py-1 font-mono text-sm"
                  >
                    <span className="mr-2 text-finnieGray-secondary">
                      {index + 1}.
                    </span>
                    {word}
                  </li>
                ))}
              </ol>
              <Button
                label="I Saved These Words"
                onClick={() => {
                  setCreatedRecoveryWords('');
                  setDialog(null);
                }}
                className={`mt-4 h-9 w-48 ${GOLD}`}
              />
            </div>
          )}
        </QsdmWalletDialog>
      )}

      {dialog === 'restore' && (
        <QsdmWalletDialog
          title="Restore with 24 Words"
          onClose={closeDialog}
          canClose={!restoringSigner}
        >
          {switchOption}
          <label
            className="text-xs text-finnieGray-secondary"
            htmlFor="qsdm-recovery-type"
          >
            Recovery type
          </label>
          <select
            id="qsdm-recovery-type"
            value={restoreRecoveryType}
            onChange={(event) => {
              setRestoreMessage('');
              setRestoreRecoveryType(event.target.value as 'native' | 'legacy');
            }}
            className={`mt-1 ${INPUT}`}
          >
            <option value="native">Newer recovery-enabled wallet</option>
            <option value="legacy">Older wallet upgraded in Hive</option>
          </select>
          <div className="pb-3 pt-1 text-xs text-finnieGray-secondary">
            {restoreRecoveryType === 'legacy'
              ? 'Use this for an older JSON wallet after Enable Recovery was completed. Hive retrieves its encrypted recovery capsule from QSDM Core.'
              : 'Use this for a wallet created with 24 QSDM Recovery Words.'}
          </div>
          <label
            className="text-xs text-finnieGray-secondary"
            htmlFor="qsdm-recovery-words"
          >
            24 QSDM Recovery Words
          </label>
          <textarea
            id="qsdm-recovery-words"
            value={restoreRecoveryWords}
            onChange={(event) => {
              setRestoreMessage('');
              setRestoreRecoveryWords(event.target.value);
            }}
            rows={4}
            autoComplete="off"
            spellCheck={false}
            className="mt-1 w-full resize-none rounded-lg border border-qsdm-border bg-black/25 p-3 font-mono text-sm text-white transition focus:border-qsdm-teal outline-none"
            placeholder="Enter all 24 words, separated by spaces"
          />
          <div className="grid grid-cols-1 gap-3 pt-3 md:grid-cols-[1fr_1fr_170px]">
            <div>
              <label
                className="text-xs text-finnieGray-secondary"
                htmlFor="qsdm-restore-passphrase"
              >
                New local passphrase
              </label>
              <input
                id="qsdm-restore-passphrase"
                value={restorePassphrase}
                onChange={(event) => setRestorePassphrase(event.target.value)}
                type="password"
                autoComplete="new-password"
                className={`mt-1 ${INPUT}`}
                placeholder="At least 12 characters"
              />
            </div>
            <div>
              <label
                className="text-xs text-finnieGray-secondary"
                htmlFor="qsdm-restore-confirm-passphrase"
              >
                Confirm new passphrase
              </label>
              <input
                id="qsdm-restore-confirm-passphrase"
                value={restoreConfirmPassphrase}
                onChange={(event) =>
                  setRestoreConfirmPassphrase(event.target.value)
                }
                type="password"
                autoComplete="new-password"
                className={`mt-1 ${INPUT}`}
              />
            </div>
            <div className="flex items-end">
              <Button
                label="Restore Wallet"
                onClick={() => restoreSigner()}
                disabled={!canRestoreSigner || restoringSigner}
                loading={restoringSigner}
                className={`h-9 w-full ${GOLD}`}
              />
            </div>
          </div>
          <ErrorMessage
            error={
              restoreSignerError
                ? `QSDM wallet restore failed: ${getErrorMessage(
                    restoreSignerError
                  )}`
                : null
            }
            className="pt-2"
          />
        </QsdmWalletDialog>
      )}

      {dialog === 'import' && (
        <QsdmWalletDialog
          title="Import Existing Wallet"
          onClose={closeDialog}
          canClose={!importingSigner}
        >
          {switchOption}
          <div className="grid grid-cols-1 gap-3 md:grid-cols-[1fr_200px_150px]">
            <div>
              <label
                className="text-xs text-finnieGray-secondary"
                htmlFor="qsdm-keystore-json"
              >
                QSDM keystore JSON
              </label>
              <input
                id="qsdm-keystore-json"
                type="file"
                accept=".json,application/json"
                onChange={handleKeystoreFileChange}
                className="mt-1 h-9 w-full rounded-lg border border-qsdm-border bg-black/25 px-3 py-1 font-mono text-sm text-white outline-none transition focus:border-qsdm-teal file:mr-3 file:rounded file:border-0 file:bg-finnieTeal-100 file:px-3 file:py-0.5 file:text-finnieBlue-dark"
              />
              {keystoreFileName && (
                <div className="pt-1 text-xs text-finnieTeal-100">
                  {keystoreFileName}
                </div>
              )}
            </div>
            <div>
              <label
                className="text-xs text-finnieGray-secondary"
                htmlFor="qsdm-keystore-passphrase"
              >
                Passphrase
              </label>
              <input
                id="qsdm-keystore-passphrase"
                value={passphrase}
                onChange={(event) => {
                  setImportMessage('');
                  setPassphrase(event.target.value);
                }}
                type="password"
                className={`mt-1 ${INPUT}`}
              />
            </div>
            <div className="flex items-end">
              <Button
                label="Import Wallet"
                onClick={() => importSigner()}
                disabled={!canImportSigner || importingSigner}
                loading={importingSigner}
                className={`h-9 w-full ${GOLD}`}
              />
            </div>
          </div>
          <ErrorMessage
            error={
              importSignerError
                ? `QSDM wallet import failed: ${getErrorMessage(
                    importSignerError
                  )}`
                : null
            }
            className="pt-2"
          />
        </QsdmWalletDialog>
      )}
    </section>
  );
}
