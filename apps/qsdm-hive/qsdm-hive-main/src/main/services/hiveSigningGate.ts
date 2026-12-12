import { getHiveVersionPolicyStatus } from './hiveVersionPolicy';

// Signing that does not go through IPC (the wallet provider broker, deep links)
// stops only on a verified "update required" from the signed release feed; a
// feed outage never blocks it. IPC endpoints keep their own gate
// (assertHiveVersionPolicyAllowsEndpoint in initHandlers.ts).
export const getHiveSigningBlock = async (): Promise<string | null> => {
  try {
    const status = await getHiveVersionPolicyStatus();
    if (!status.compatible && status.reason === 'version-mismatch') {
      return `QSDM Hive ${status.currentVersion} must be updated${
        status.requiredVersion ? ` (required: ${status.requiredVersion})` : ''
      } before it signs again. Open QSDM Hive to update. Nothing was signed.`;
    }
  } catch (error) {
    console.warn(
      'QSDM Hive could not read its version policy before signing',
      error
    );
  }
  return null;
};
