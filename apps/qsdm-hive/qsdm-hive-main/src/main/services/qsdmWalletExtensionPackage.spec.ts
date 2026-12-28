import fs from 'fs';
import path from 'path';

// Hive carries the browser wallet extension in resources/wallet-extension. A
// file missing there leaves a popup without its script and style, and no
// approval window, so Hive must carry every file of the extension's own package.
const hiveRoot = path.resolve(__dirname, '../../..');
const extensionRoot = path.resolve(
  hiveRoot,
  '../../qsdm-hive-wallet-extension'
);

const packagedFiles = () => {
  const script = fs.readFileSync(
    path.join(extensionRoot, 'package-extension.ps1'),
    'utf8'
  );
  const list = /\$packageFiles = @\(([\s\S]*?)\n\)/.exec(script)?.[1] || '';
  return Array.from(list.matchAll(/'([^']+)'/g), (match) => match[1]);
};

const hiveFilter = (): string[] => {
  const config = JSON.parse(
    fs.readFileSync(path.join(hiveRoot, 'electron-builder.json'), 'utf8')
  ) as { extraResources: Array<{ to: string; filter?: string[] }> };
  return (
    config.extraResources.find(({ to }) => to === 'wallet-extension')?.filter ||
    []
  );
};

describe('the wallet extension inside the Hive package', () => {
  it('has every file of the extension package', () => {
    const files = packagedFiles();
    expect(files).toContain('manifest.json');
    expect(files).toContain('approve.html');
    const filter = hiveFilter();
    expect(files.filter((file) => !filter.includes(file))).toEqual([]);
  });

  it('names only files that exist', () => {
    expect(
      hiveFilter().filter(
        (file) => !fs.existsSync(path.join(extensionRoot, file))
      )
    ).toEqual([]);
  });
});
