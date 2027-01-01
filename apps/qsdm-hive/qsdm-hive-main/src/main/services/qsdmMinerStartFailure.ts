// Plain words for the usual reasons the miner cannot start, from what the
// miner and its GPU program printed. NVIDIA's own texts are the ones
// cudaGetErrorString returns (CUDA 12.9).
const REASONS: { pattern: RegExp; reason: string }[] = [
  {
    // The GPU program holds no code for this card generation.
    pattern: /no kernel image is available/i,
    reason:
      'Your graphics card is not supported by this version of QSDM Hive. Install the newest Hive and start the miner again.',
  },
  {
    pattern: /requires CUDA compute capability/i,
    reason:
      'Your graphics card is too old to mine. Mining needs an NVIDIA GTX 16 or RTX 20 series card, or a newer one.',
  },
  {
    pattern:
      /CUDA driver version is insufficient|PTX JIT compil|PTX was compiled with an unsupported toolchain/i,
    reason:
      'Your NVIDIA driver is too old. Install the newest driver from nvidia.com, restart the computer and start the miner again.',
  },
  {
    pattern: /out of memory/i,
    reason:
      'Your graphics card has too little free memory. Close games and other programs that use it, then start the miner again.',
  },
  {
    // Windows: ERROR_VIRUS_INFECTED when the program is started.
    pattern: /contains a virus or potentially unwanted software/i,
    reason:
      'Your antivirus program blocked the miner. Allow QSDM Hive in it, then start the miner again.',
  },
  {
    pattern: /was not found beside qsdmminer-console/i,
    reason:
      'A part of the miner is missing. An antivirus program may have removed it. Allow QSDM Hive in it and install Hive again.',
  },
  {
    pattern: /no CUDA-capable device is detected|no CUDA device is available/i,
    reason:
      'Hive cannot reach your NVIDIA graphics card. Install the newest driver from nvidia.com, restart the computer and start the miner again.',
  },
];

// '' when the output matches none of them: the caller then shows only the
// technical message.
export const explainQsdmMinerStartFailure = (output: string) =>
  REASONS.find(({ pattern }) => pattern.test(output))?.reason || '';
