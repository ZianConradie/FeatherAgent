import Atk from 'gi://Atk';
import Clutter from 'gi://Clutter';
import GLib from 'gi://GLib';
import St from 'gi://St';
import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';
import * as Main from 'resource:///org/gnome/shell/ui/main.js';

const POLL_MS = 100;
const STATE_MAX_AGE_MS = 2500;

export default class FeatherAgentIndicator extends Extension {
    enable() {
        this._stylesheet = this.getStylesheet();
        if (this._stylesheet)
            Main.themeManager.loadStylesheet(this._stylesheet);

        const runtimeDir = GLib.getenv('XDG_RUNTIME_DIR');
        if (!runtimeDir) {
            log('FeatherAgent indicator: XDG_RUNTIME_DIR is unavailable');
            return;
        }
        this._statePath = `${runtimeDir}/featheragent/computer-use-indicator/state.json`;
        this._stopPath = `${runtimeDir}/featheragent/computer-use-indicator/stop.json`;
        this._lastClickStamp = '';

        this._tint = new St.Widget({
            style_class: 'featheragent-computer-use-tint',
            reactive: false,
            can_focus: false,
            track_hover: false,
        });
        this._cursor = new St.Widget({
            style_class: 'featheragent-computer-use-cursor',
            reactive: false,
            can_focus: false,
        });
        this._pulse = new St.Widget({
            style_class: 'featheragent-computer-use-pulse',
            reactive: false,
            can_focus: false,
            opacity: 0,
        });
        this._stop = new St.Button({
            style_class: 'featheragent-computer-use-stop',
            label: 'FeatherAgent is controlling this screen · Stop',
            reactive: true,
            can_focus: true,
            track_hover: true,
            accessible_name: 'Stop FeatherAgent Computer Use',
            accessible_role: Atk.Role.PUSH_BUTTON,
        });
        this._stop.connect('clicked', () => this._requestStop());

        Main.uiGroup.add_child(this._tint);
        Main.uiGroup.add_child(this._cursor);
        Main.uiGroup.add_child(this._pulse);
        Main.uiGroup.add_child(this._stop);
        this._hide();

        this._stageChanged = global.stage.connect('notify::allocation', () => this._layout());
        this._layout();
        this._source = GLib.timeout_add(GLib.PRIORITY_DEFAULT, POLL_MS, () => this._poll());
    }

    disable() {
        if (this._source) {
            GLib.Source.remove(this._source);
            this._source = 0;
        }
        if (this._stageChanged) {
            global.stage.disconnect(this._stageChanged);
            this._stageChanged = 0;
        }
        for (const actor of [this._stop, this._pulse, this._cursor, this._tint]) {
            if (actor) {
                actor.remove_all_transitions();
                actor.destroy();
            }
        }
        this._stop = null;
        this._pulse = null;
        this._cursor = null;
        this._tint = null;
        if (this._stylesheet) {
            Main.themeManager.unloadStylesheet(this._stylesheet);
            this._stylesheet = null;
        }
    }

    _layout() {
        if (!this._tint)
            return;
        const [width, height] = global.stage.get_size();
        this._tint.set_position(0, 0);
        this._tint.set_size(width, height);
        this._stop.set_position(Math.max(8, Math.floor((width - 290) / 2)), 10);
        this._stop.set_size(290, 42);
    }

    _poll() {
        let state = null;
        try {
            const [ok, contents] = GLib.file_get_contents(this._statePath);
            if (ok)
                state = JSON.parse(new TextDecoder().decode(contents));
        } catch (_) {
            this._hide();
            return GLib.SOURCE_CONTINUE;
        }

        if (!state?.active || !state.updated ||
            Date.now() - Date.parse(state.updated) > STATE_MAX_AGE_MS || state.hidden) {
            this._hide();
            return GLib.SOURCE_CONTINUE;
        }

        this._tint.show();
        this._cursor.show();
        this._stop.show();
        this._cursor.set_position(Math.max(0, Number(state.x) || 0), Math.max(0, Number(state.y) || 0));
        if (state.click) {
            const stamp = String(state.call_id || state.updated);
            if (stamp !== this._lastClickStamp) {
                this._lastClickStamp = stamp;
                this._animateClick(Number(state.x) || 0, Number(state.y) || 0);
            }
        }
        return GLib.SOURCE_CONTINUE;
    }

    _animateClick(x, y) {
        this._pulse.remove_all_transitions();
        this._pulse.set_position(x - 18, y - 18);
        this._pulse.set_size(36, 36);
        this._pulse.opacity = 220;
        this._pulse.scale_x = 0.7;
        this._pulse.scale_y = 0.7;
        this._pulse.show();
        this._pulse.ease({
            opacity: 0,
            scale_x: 1.9,
            scale_y: 1.9,
            duration: 430,
            mode: Clutter.AnimationMode.EASE_OUT_QUAD,
        });
    }

    _requestStop() {
        try {
            const [ok, contents] = GLib.file_get_contents(this._statePath);
            if (!ok)
                return;
            const state = JSON.parse(new TextDecoder().decode(contents));
            if (!state.active || !state.stop_token)
                return;
            GLib.file_set_contents(this._stopPath, JSON.stringify({token: state.stop_token}));
            this._hide();
        } catch (error) {
            log(`FeatherAgent indicator stop failed: ${error}`);
        }
    }

    _hide() {
        this._tint?.hide();
        this._cursor?.hide();
        this._pulse?.hide();
        this._stop?.hide();
    }
}
