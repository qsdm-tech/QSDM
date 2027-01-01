/**
 * @jest-environment node
 */
// cspell:words qsdmminer
import { explainQsdmMinerStartFailure } from './qsdmMinerStartFailure';
import { buildProcessStartupExitDetail } from './qsdmSystemTasks';

describe('explainQsdmMinerStartFailure', () => {
  it.each([
    [
      'qsdm-miner-cuda-solver: solve_kernel launch: no kernel image is available for execution on the device',
      'is not supported by this version',
    ],
    [
      'qsdm-miner-cuda-solver: GPU requires CUDA compute capability 7.5 or newer',
      'too old to mine',
    ],
    [
      'qsdm-miner-cuda-solver: cudaGetDeviceCount: CUDA driver version is insufficient for CUDA runtime version',
      'driver is too old',
    ],
    [
      'qsdm-miner-cuda-solver: solve_kernel launch: a PTX JIT compilation failed',
      'driver is too old',
    ],
    [
      'qsdm-miner-cuda-solver: cudaMalloc DAG: out of memory',
      'too little free memory',
    ],
    [
      'CUDA proof solver required: start CUDA proof solver: fork/exec C:\\x.exe: Operation did not complete successfully because the file contains a virus or potentially unwanted software.',
      'antivirus program blocked',
    ],
    [
      'CUDA proof solver required: CUDA proof solver "qsdm-miner-cuda-solver.exe" was not found beside qsdmminer-console; reinstall the latest QSDM Hive',
      'A part of the miner is missing',
    ],
    [
      'qsdm-miner-cuda-solver: cudaGetDeviceCount: no CUDA-capable device is detected',
      'cannot reach your NVIDIA graphics card',
    ],
  ])('explains %p', (output, words) => {
    expect(explainQsdmMinerStartFailure(output)).toContain(words);
  });

  it('says nothing about an error it does not know', () => {
    expect(explainQsdmMinerStartFailure('')).toBe('');
    expect(
      explainQsdmMinerStartFailure('load config: miner.toml: line 1')
    ).toBe('');
  });

  it('puts the plain words on the first line and keeps the details', () => {
    const detail = buildProcessStartupExitDetail(
      'QSDM Miner',
      4,
      null,
      'miner.log',
      {
        stderr:
          'CUDA proof solver required: CUDA proof solver startup: EOF\nqsdm-miner-cuda-solver: solve_kernel launch: no kernel image is available for execution on the device',
        logBefore: null,
      }
    );

    expect(detail.split('\n')[0]).toBe(
      'Your graphics card is not supported by this version of QSDM Hive. Install the newest Hive and start the miner again.'
    );
    expect(detail).toContain(
      '\n\nDetails: QSDM Miner exited during startup with code 4 and signal null.'
    );
    expect(detail).toContain('no kernel image is available');
  });

  it('leaves other programs alone', () => {
    expect(
      buildProcessStartupExitDetail('QSDM Edge Worker', 1, null, 'edge.log', {
        stderr: 'out of memory',
        logBefore: null,
      })
    ).toMatch(/^QSDM Edge Worker exited during startup/);
  });
});
