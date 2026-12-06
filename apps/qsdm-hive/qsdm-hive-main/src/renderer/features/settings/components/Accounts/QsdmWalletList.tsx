import React, { ReactNode, useState } from 'react';
import toast from 'react-hot-toast';
import { useMutation, useQuery, useQueryClient } from 'react-query';

import { Button, ErrorMessage, LoadingSpinner } from 'renderer/components/ui';
import {
  activateQsdmWallet,
  forgetQsdmWallet,
  listQsdmWallets,
  QueryKeys,
  recoverQsdmWallet,
  renameQsdmWallet,
} from 'renderer/services';

import type { QsdmStoredWallet } from 'models/api/qsdm';

const getErrorMessage = (error: unknown) => {
  if (error instanceof Error) return error.message;
  return String(error);
};

const shortAddress = (address: string) =>
  address.length > 24
    ? `${address.slice(0, 10)}...${address.slice(-10)}`
    : address;

const formatDate = (value: string) => {
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? '' : parsed.toLocaleDateString();
};

const SOURCE_LABELS: Record<QsdmStoredWallet['source'], string> = {
  created: 'Created in Hive',
  imported: 'Imported',
  restored: 'Restored with 24 words',
  migrated: 'Your first wallet',
  recovered: 'Recovered backup',
};

/** Every wallet Hive holds, which one is active, and the wallets older Hive versions replaced (recoverable). */
export function QsdmWalletList({
  actions,
  footer,
  className = '',
}: {
  /** Buttons beside the Wallets title (Create, Restore, Import). */
  actions?: ReactNode;
  /** Shown under the list (the results of Create, Restore and Import). */
  footer?: ReactNode;
  className?: string;
}) {
  const queryClient = useQueryClient();
  const [renaming, setRenaming] = useState('');
  const [renameLabel, setRenameLabel] = useState('');
  const [forgetting, setForgetting] = useState('');
  const [forgetConfirm, setForgetConfirm] = useState('');

  const {
    data: list,
    isLoading,
    error: listError,
  } = useQuery([QueryKeys.QsdmWalletList], listQsdmWallets, {
    refetchInterval: 15000,
  });

  const refreshAll = async () => {
    await queryClient.invalidateQueries([QueryKeys.QsdmWalletList]);
    await queryClient.invalidateQueries([QueryKeys.QsdmCoreStatus]);
    await queryClient.invalidateQueries([QueryKeys.QsdmCellAccount]);
    await queryClient.invalidateQueries([QueryKeys.AccountBalance]);
    await queryClient.invalidateQueries([QueryKeys.MainAccountBalance]);
  };

  const {
    mutate: activate,
    isLoading: activating,
    error: activateError,
  } = useMutation((address: string) => activateQsdmWallet({ address }), {
    onSuccess: async (result) => {
      toast.success(
        result.unlocked
          ? `Switched to wallet ${shortAddress(result.address)}`
          : `Switched to wallet ${shortAddress(
              result.address
            )}. Unlock it under Recovery and backup with its passphrase.`
      );
      await refreshAll();
    },
  });

  const {
    mutate: rename,
    isLoading: renamingWallet,
    error: renameError,
  } = useMutation(
    () => renameQsdmWallet({ address: renaming, label: renameLabel.trim() }),
    {
      onSuccess: async () => {
        setRenaming('');
        setRenameLabel('');
        await refreshAll();
      },
    }
  );

  const {
    mutate: forget,
    isLoading: forgettingWallet,
    error: forgetError,
  } = useMutation(
    () =>
      forgetQsdmWallet({
        address: forgetting,
        confirmAddress: forgetConfirm.trim(),
      }),
    {
      onSuccess: async (result) => {
        toast.success(
          `Removed ${shortAddress(
            result.address
          )} from Hive. Its files were moved to the wallets trash folder.`
        );
        setForgetting('');
        setForgetConfirm('');
        await refreshAll();
      },
    }
  );

  const {
    mutate: recover,
    isLoading: recovering,
    error: recoverError,
  } = useMutation(
    (backupFile: string) =>
      recoverQsdmWallet({ backupFile, label: 'Recovered wallet' }),
    {
      onSuccess: async (result) => {
        toast.success(
          `Added ${shortAddress(result.address)} back to your wallets.`
        );
        await refreshAll();
      },
    }
  );

  const actionError =
    activateError || renameError || forgetError || recoverError || listError;
  const busy = activating || renamingWallet || forgettingWallet || recovering;

  return (
    <div
      className={`flex min-h-0 flex-col rounded-lg border border-qsdm-border bg-black/20 p-3 ${className}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-baseline gap-2">
          <div className="text-base font-semibold">Wallets</div>
          <span className="text-xs text-finnieGray-secondary">
            {list?.wallets.length || 0} in Hive
          </span>
        </div>
        {actions}
      </div>
      <div className="pt-1 text-xs text-finnieGray-secondary">
        Hive keeps every wallet you create, import or restore. Mining, the Pool
        Miner, Transfer and connected sites use the active wallet.
      </div>

      {list?.minerRunning && (
        <div className="mt-2 rounded-lg border border-qsdm-warn/40 bg-qsdm-warn/5 px-3 py-2 text-xs text-finnieOrange">
          A miner task is running and signs with the active wallet. Stop the
          QSDM Miner or Pool Miner task before switching wallets.
        </div>
      )}

      <div className="mt-2 min-h-[64px] flex-1 overflow-y-auto pr-1">
        {isLoading ? (
          <LoadingSpinner />
        ) : list?.wallets.length ? (
          <div className="divide-y divide-qsdm-border">
            {list.wallets.map((wallet) => {
              const isActive = wallet.address === list.active;
              return (
                <div
                  key={wallet.address}
                  data-testid="qsdm-wallet-row"
                  className="py-1.5"
                >
                  <div className="flex items-center justify-between gap-3">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2 text-sm font-semibold">
                        <span className="truncate">{wallet.label}</span>
                        {isActive && (
                          <span className="rounded-full border border-qsdm-success/40 bg-qsdm-success/10 px-2 text-[11px] text-qsdm-success">
                            Active
                          </span>
                        )}
                      </div>
                      <div className="flex flex-wrap items-baseline gap-x-2 text-[11px] text-finnieGray-secondary">
                        <div
                          className="font-mono text-xs"
                          title={wallet.address}
                        >
                          {shortAddress(wallet.address)}
                        </div>
                        <span>
                          {SOURCE_LABELS[wallet.source]}
                          {formatDate(wallet.addedAt)
                            ? ` | Added ${formatDate(wallet.addedAt)}`
                            : ''}
                        </span>
                      </div>
                    </div>
                    <div className="flex shrink-0 gap-2">
                      {!isActive && (
                        <Button
                          label="Use This Wallet"
                          onClick={() => activate(wallet.address)}
                          disabled={busy || !!list.minerRunning}
                          loading={activating}
                          className="h-8 w-32 text-xs border-qsdm-gold/60 bg-qsdm-gold text-qsdm-bg hover:border-qsdm-gold hover:brightness-105"
                        />
                      )}
                      <Button
                        label="Rename"
                        onClick={() => {
                          setForgetting('');
                          setRenaming(wallet.address);
                          setRenameLabel(wallet.label);
                        }}
                        disabled={busy}
                        className="h-8 w-20 text-xs"
                      />
                      {!isActive && (
                        <Button
                          label="Remove"
                          onClick={() => {
                            setRenaming('');
                            setForgetting(wallet.address);
                            setForgetConfirm('');
                          }}
                          disabled={busy}
                          className="h-8 w-20 text-xs"
                        />
                      )}
                    </div>
                  </div>

                  {renaming === wallet.address && (
                    <div className="mt-2 flex flex-wrap items-end gap-2">
                      <input
                        value={renameLabel}
                        onChange={(event) => setRenameLabel(event.target.value)}
                        maxLength={40}
                        aria-label="Wallet name"
                        className="h-8 w-64 rounded-lg border border-qsdm-border bg-black/25 px-3 text-sm text-white outline-none transition focus:border-qsdm-teal"
                      />
                      <Button
                        label="Save"
                        onClick={() => rename()}
                        disabled={!renameLabel.trim() || renamingWallet}
                        loading={renamingWallet}
                        className="h-8 w-20 text-xs"
                      />
                      <Button
                        label="Cancel"
                        onClick={() => setRenaming('')}
                        className="h-8 w-20 text-xs"
                      />
                    </div>
                  )}

                  {forgetting === wallet.address && (
                    <div className="mt-2 rounded-lg border border-qsdm-warn/50 bg-qsdm-warn/5 p-3">
                      <div className="text-sm font-semibold">
                        Remove this wallet from Hive?
                      </div>
                      <div className="pt-1 break-all font-mono text-xs">
                        {wallet.address}
                      </div>
                      <div className="pt-1 text-xs text-finnieOrange">
                        Hive moves its files to the wallets trash folder; it
                        deletes nothing. Keep this wallet&apos;s 24 Recovery
                        Words (or its JSON backup and passphrase): you need them
                        to add it back. Its CELL stays on the network.
                      </div>
                      <label
                        className="block pt-2 text-xs text-finnieGray-secondary"
                        htmlFor={`qsdm-forget-${wallet.address}`}
                      >
                        Type or paste the full address to confirm
                      </label>
                      <div className="flex flex-wrap items-center gap-2 pt-1">
                        <input
                          id={`qsdm-forget-${wallet.address}`}
                          value={forgetConfirm}
                          onChange={(event) =>
                            setForgetConfirm(event.target.value)
                          }
                          autoComplete="off"
                          spellCheck={false}
                          className="h-8 min-w-0 flex-1 rounded-lg border border-qsdm-border bg-black/25 px-3 font-mono text-xs text-white outline-none transition focus:border-qsdm-teal"
                        />
                        <Button
                          label="Remove Wallet"
                          onClick={() => forget()}
                          disabled={
                            forgetConfirm.trim().toLowerCase() !==
                              wallet.address.toLowerCase() || forgettingWallet
                          }
                          loading={forgettingWallet}
                          className="h-8 w-32 text-xs"
                        />
                        <Button
                          label="Cancel"
                          onClick={() => setForgetting('')}
                          className="h-8 w-20 text-xs"
                        />
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        ) : (
          <div className="text-sm text-finnieGray-secondary">
            No wallet yet. Create, restore or import one with the buttons above.
          </div>
        )}

        {!!list?.recoverable.length && (
          <div className="mt-2 rounded-lg border border-qsdm-teal/40 bg-qsdm-teal/5 p-3">
            <div className="text-sm font-semibold">Recovered wallets</div>
            <div className="pt-1 text-xs text-finnieGray-secondary">
              An older Hive version set these wallets aside when another wallet
              was imported or restored. Add them back to your wallets; nothing
              else changes.
            </div>
            <div className="divide-y divide-qsdm-border pt-1">
              {list.recoverable.map((backup) => (
                <div
                  key={backup.backupFile}
                  className="flex items-center justify-between gap-3 py-1.5"
                >
                  <div className="min-w-0">
                    <div className="font-mono text-xs" title={backup.address}>
                      {shortAddress(backup.address)}
                    </div>
                    <div className="text-[11px] text-finnieGray-secondary">
                      Set aside {formatDate(backup.backedUpAt)}
                      {backup.hasPassphraseBackup
                        ? ''
                        : ' | You will need its passphrase to unlock it'}
                    </div>
                  </div>
                  <Button
                    label="Add Back"
                    onClick={() => recover(backup.backupFile)}
                    disabled={busy}
                    loading={recovering}
                    className="h-8 w-24 text-xs border-qsdm-gold/60 bg-qsdm-gold text-qsdm-bg hover:border-qsdm-gold hover:brightness-105"
                  />
                </div>
              ))}
            </div>
          </div>
        )}
      </div>

      {footer}

      <ErrorMessage
        error={actionError ? `Wallets: ${getErrorMessage(actionError)}` : null}
        className="pt-1"
      />
    </div>
  );
}
