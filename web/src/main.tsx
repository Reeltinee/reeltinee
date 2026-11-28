// First, so the old keys move before any module reads storage.
import './lib/adoptLegacyStorage';
import { render } from 'preact';
import { App } from './App';
import { applyTheme, storedTheme } from './brand/theme';
import './index.css';
import { prepareNewPlayer } from './lib/webgpu';

applyTheme(storedTheme());
render(<App />, document.getElementById('app')!);
prepareNewPlayer();
