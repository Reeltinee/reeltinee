// First, so the old keys move before any module reads storage.
import './lib/adoptLegacyStorage';
import { render } from 'preact';
import { App } from './App';
import { applyTheme, storedTheme } from './brand/theme';
import './index.css';
import { installLogCapture } from './lib/sendLog';
import { prepareNewPlayer } from './lib/webgpu';

// Settings, About, Send Log sends the recent lines.
installLogCapture();
applyTheme(storedTheme());
render(<App />, document.getElementById('app')!);
prepareNewPlayer();
