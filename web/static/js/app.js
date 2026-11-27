// Sokit Web 前端。与后端通过单个 WebSocket 通信：请求带 req_id，后端以 ack 应答；状态与数据以推送方式下发。
(function () {
    'use strict';

    // ===================== 通用工具 =====================
    const $ = (sel, root = document) => root.querySelector(sel);
    const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

    const store = {
        get(key, def) {
            try { const v = localStorage.getItem('sokit.' + key); return v === null ? def : JSON.parse(v); } catch (e) { return def; }
        },
        set(key, val) {
            try { localStorage.setItem('sokit.' + key, JSON.stringify(val)); } catch (e) { /* 隐私模式等 */ }
        },
    };

    function el(tag, cls, text) {
        const e = document.createElement(tag);
        if (cls) e.className = cls;
        if (text !== undefined && text !== null) e.textContent = text;
        return e;
    }

    function formatBytes(n) {
        n = Number(n) || 0;
        if (n < 1024) return n + ' B';
        const units = ['KB', 'MB', 'GB', 'TB'];
        let i = -1;
        do { n /= 1024; i++; } while (n >= 1024 && i < units.length - 1);
        return n.toFixed(n < 10 ? 2 : 1) + ' ' + units[i];
    }
    const formatRate = (n) => formatBytes(Math.round(n)) + '/s';

    function formatDuration(sec) {
        sec = Math.max(0, Math.floor(sec));
        const d = Math.floor(sec / 86400), h = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60), s = sec % 60;
        if (d) return d + '天' + h + '时';
        if (h) return h + '时' + m + '分';
        if (m) return m + '分' + s + '秒';
        return s + '秒';
    }

    function since(iso) {
        const t = Date.parse(iso);
        return isNaN(t) ? '' : formatDuration((Date.now() - t) / 1000);
    }

    const nearBottom = (box) => box.scrollHeight - box.scrollTop - box.clientHeight < 40;

    function validPort(v) {
        const n = Number(String(v).trim());
        return Number.isInteger(n) && n >= 1 && n <= 65535;
    }

    function markInvalid(input, bad) {
        if (bad) input.setAttribute('aria-invalid', 'true'); else input.removeAttribute('aria-invalid');
        return bad;
    }

    function download(name, content, type) {
        const blob = new Blob([content], { type: type || 'text/plain;charset=utf-8' });
        const a = el('a');
        a.href = URL.createObjectURL(blob);
        a.download = name;
        document.body.appendChild(a);
        a.click();
        setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 0);
    }

    async function copyText(text) {
        try {
            await navigator.clipboard.writeText(text);
        } catch (e) {
            const ta = el('textarea');
            ta.value = text;
            document.body.appendChild(ta);
            ta.select();
            document.execCommand('copy');
            ta.remove();
        }
    }

    function stamp() {
        const d = new Date();
        const p = (n, w = 2) => String(n).padStart(w, '0');
        return p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
    }

    // ===================== 字节显示 =====================
    const HEX = '0123456789ABCDEF';
    const utf8 = new TextDecoder('utf-8', { fatal: true });

    function b64ToBytes(b64) {
        const bin = atob(b64 || '');
        const out = new Uint8Array(bin.length);
        for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
        return out;
    }

    function toHex(bytes) {
        let s = '';
        for (let i = 0; i < bytes.length; i++) {
            if (i) s += ' ';
            s += HEX[bytes[i] >> 4] + HEX[bytes[i] & 15];
        }
        return s;
    }

    function isPrintableChar(s) {
        const c = s.codePointAt(0);
        return !(c < 0x20 || (c >= 0x7f && c < 0xa0) || c === 0xfffd || (c >= 0x200b && c <= 0x200f) || c === 0xfeff);
    }

    // 与后端 DisplayText 一致：可打印 UTF-8 原样显示，换行/制表保留，其余字节以 [XX] 高亮显示；去掉末尾换行
    function renderText(bytes, parent) {
        let end = bytes.length;
        for (;;) {
            if (end >= 2 && bytes[end - 2] === 0x0d && bytes[end - 1] === 0x0a) end -= 2;
            else if (end >= 1 && bytes[end - 1] === 0x0a) end -= 1;
            else break;
        }
        let text = '';
        let pending = [];
        const flushText = () => { if (text) { parent.appendChild(document.createTextNode(text)); text = ''; } };
        const flushEsc = () => {
            if (pending.length) { flushText(); parent.appendChild(el('span', 'esc', '[' + toHex(pending) + ']')); pending = []; }
        };
        for (let i = 0; i < end;) {
            const b = bytes[i];
            if (b === 0x0d && bytes[i + 1] === 0x0a) { flushEsc(); text += '\n'; i += 2; continue; }
            if (b === 0x0a || b === 0x09 || (b >= 0x20 && b < 0x7f)) { flushEsc(); text += String.fromCharCode(b); i++; continue; }
            if (b >= 0xc2 && b <= 0xf4) {
                const len = b < 0xe0 ? 2 : b < 0xf0 ? 3 : 4;
                if (i + len <= end) {
                    try {
                        const s = utf8.decode(bytes.subarray(i, i + len));
                        if (isPrintableChar(s)) { flushEsc(); text += s; i += len; continue; }
                    } catch (e) { /* 非法序列，按字节显示 */ }
                }
            }
            pending.push(b);
            i++;
        }
        flushEsc();
        flushText();
    }

    function bytesToPlain(bytes, hex) {
        if (hex) return toHex(bytes);
        const span = el('span');
        renderText(bytes, span);
        return span.textContent;
    }

    // ===================== 日志与提示 =====================
    const logList = $('#log-list');
    const logCount = $('#log-count');
    const LOG_MAX = 500;

    function log(text, level) {
        const follow = nearBottom(logList);
        const row = el('div', 'log-entry ' + (level || 'info'));
        row.appendChild(el('time', null, stamp()));
        row.appendChild(el('span', null, text));
        logList.appendChild(row);
        while (logList.childElementCount > LOG_MAX) logList.firstElementChild.remove();
        logCount.textContent = logList.childElementCount;
        if (follow) logList.scrollTop = logList.scrollHeight;
    }

    function toast(text, level) {
        const t = el('div', 'toast ' + (level || 'info'), text);
        t.setAttribute('role', level === 'error' ? 'alert' : 'status');
        $('#toasts').appendChild(t);
        setTimeout(() => t.remove(), level === 'error' ? 6000 : 3500);
    }

    function fail(err, prefix) {
        const msg = (prefix ? prefix + '：' : '') + (err && err.message ? err.message : String(err));
        toast(msg, 'error');
        log(msg, 'error');
    }

    // 按钮忙碌态：请求期间禁用并显示加载动画
    async function withBusy(btn, fn) {
        btn.classList.add('busy');
        btn.disabled = true;
        try { return await fn(); } finally { btn.classList.remove('busy'); btn.disabled = false; }
    }

    // ===================== 后端连接 =====================
    const conn = {
        ws: null,
        seq: 0,
        retry: 0,
        online: false,
        pending: new Map(),
        handlers: {},
        openHandlers: [],

        connect() {
            const ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/ws');
            this.ws = ws;
            ws.onopen = () => {
                this.retry = 0;
                this.setOnline(true);
                this.openHandlers.forEach((fn) => fn());
            };
            ws.onmessage = (ev) => {
                let msg;
                try { msg = JSON.parse(ev.data); } catch (e) { return; }
                if (msg.type === 'ack') {
                    const p = this.pending.get(msg.req_id);
                    if (!p) return;
                    this.pending.delete(msg.req_id);
                    clearTimeout(p.timer);
                    if (msg.ok) p.resolve(msg.data); else p.reject(new Error(msg.error || '请求失败'));
                    return;
                }
                const h = this.handlers[msg.type];
                if (h) {
                    try { h(msg.data || {}); } catch (e) { console.error(msg.type, e); }
                }
            };
            ws.onclose = () => {
                const wasOnline = this.online;
                this.setOnline(false);
                this.pending.forEach((p) => { clearTimeout(p.timer); p.reject(new Error('与后端的连接已断开')); });
                this.pending.clear();
                if (wasOnline) log('与后端的连接已断开，正在重连…', 'warn');
                setTimeout(() => this.connect(), Math.min(5000, 400 * Math.pow(2, this.retry++)));
            };
        },

        setOnline(on) {
            this.online = on;
            document.body.classList.toggle('offline', !on);
            $('#offline-banner').hidden = on;
            const pill = $('#ws-status');
            pill.textContent = on ? '后端已连接' : '未连接后端';
            pill.className = 'pill ' + (on ? 'pill-on' : 'pill-off');
        },

        request(type, data, timeout = 15000) {
            return new Promise((resolve, reject) => {
                if (!this.online) { reject(new Error('未连接到后端')); return; }
                const id = ++this.seq;
                const timer = setTimeout(() => { this.pending.delete(id); reject(new Error('请求超时')); }, timeout);
                this.pending.set(id, { resolve, reject, timer });
                this.ws.send(JSON.stringify({ type, req_id: id, data: data || {} }));
            });
        },

        on(type, fn) { this.handlers[type] = fn; },
        onOpen(fn) { this.openHandlers.push(fn); },
    };

    // ===================== 数据收发面板（客户端/服务端共用） =====================
    const DATA_MAX = 2000;
    const LINE_BYTES_MAX = 4096; // 单条记录最多显示的字节数，超出截断（复制/保存仍为完整数据）
    const EOLS = { none: '', lf: '\n', crlf: '\r\n', cr: '\r' };

    class DataPanel {
        constructor(root, opts) {
            this.opts = opts;
            root.appendChild($('#io-template').content.cloneNode(true));
            const ref = (name) => $('[data-ref="' + name + '"]', root);
            this.view = ref('view');
            this.emptyEl = ref('empty');
            this.countersEl = ref('counters');
            this.input = ref('input');
            this.eol = ref('eol');
            this.eolWrap = ref('eol-wrap');
            this.loop = ref('loop');
            this.interval = ref('interval');
            this.targetEl = ref('target');
            this.sendBtn = $('[data-act="send"]', root);

            const uid = 'io-' + opts.kind;
            this.input.id = uid + '-input';
            ref('input-label').htmlFor = this.input.id;

            this.items = [];
            this.hex = false;
            this.mode = store.get(opts.kind + '.mode', 'text');
            this.visible = false;
            this.dirty = false;
            this.stats = { rx: 0, tx: 0, rxN: 0, txN: 0 };
            this.loopTimer = null;
            this.lastSeq = 0;

            this.input.value = store.get(opts.kind + '.draft', '');
            this.eol.value = EOLS[store.get(opts.kind + '.eol', 'lf')] !== undefined ? store.get(opts.kind + '.eol', 'lf') : 'lf';

            $$('[data-view]', root).forEach((b) => b.addEventListener('click', () => {
                $$('[data-view]', root).forEach((x) => x.classList.toggle('active', x === b));
                this.hex = b.dataset.view === 'hex';
                this.rerender();
            }));
            $$('[data-mode]', root).forEach((b) => b.addEventListener('click', () => this.setMode(b.dataset.mode)));
            this.setMode(this.mode);

            ref('ts').addEventListener('change', (e) => this.view.classList.toggle('show-ts', e.target.checked));
            this.follow = ref('follow');
            $('[data-act="clear"]', root).addEventListener('click', () => {
                this.clear();
                conn.request('data_clear', { kind: opts.kind }).catch(() => { /* 离线时仅清本地 */ });
            });
            $('[data-act="copy"]', root).addEventListener('click', () => {
                copyText(this.exportText()).then(() => toast('已复制到剪贴板', 'success'));
            });
            $('[data-act="save"]', root).addEventListener('click', () => {
                download('sokit-' + opts.kind + '-' + new Date().toISOString().replace(/[:.]/g, '-') + '.txt', this.exportText());
            });

            this.sendBtn.addEventListener('click', () => this.onSendClick());
            this.input.addEventListener('keydown', (e) => {
                if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); this.onSendClick(); }
            });
            let draftTimer;
            this.input.addEventListener('input', () => {
                clearTimeout(draftTimer);
                draftTimer = setTimeout(() => store.set(opts.kind + '.draft', this.input.value), 400);
            });
            this.eol.addEventListener('change', () => store.set(opts.kind + '.eol', this.eol.value));
            this.loop.addEventListener('change', () => { if (!this.loop.checked) this.stopLoop(); });

            // 本地操作在离线时也可用
            $$('[data-view], [data-act="copy"], [data-act="save"], [data-act="clear"], [data-mode]', root)
                .forEach((b) => b.classList.add('local'));
        }

        setMode(mode) {
            this.mode = mode === 'hex' ? 'hex' : 'text';
            store.set(this.opts.kind + '.mode', this.mode);
            $$('[data-mode]', this.sendBtn.closest('.send-card')).forEach((x) => x.classList.toggle('active', x.dataset.mode === this.mode));
            this.eolWrap.hidden = this.mode === 'hex';
            this.input.placeholder = this.mode === 'hex'
                ? '输入十六进制，如 48 65 6C 6C 6F 或 48656C6C6F，Ctrl+Enter 发送'
                : '输入要发送的内容，Ctrl+Enter 发送';
        }

        setTarget(text) { this.targetEl.textContent = text ? '发送到：' + text : ''; }

        push(batch) {
            const added = [];
            (batch.items || []).forEach((it) => {
                // 页面加载时 get_state 的历史可能已包含下一次推送中的数据，按序号去重
                if (it.seq) {
                    if (it.seq <= this.lastSeq) return;
                    this.lastSeq = it.seq;
                }
                const bytes = b64ToBytes(it.b64);
                const e = { t: it.t, dir: it.dir, addr: it.addr || '', bytes };
                if (it.dir === 'rx') { this.stats.rx += bytes.length; this.stats.rxN++; } else { this.stats.tx += bytes.length; this.stats.txN++; }
                added.push(e);
            });
            if (batch.dropped > 0) added.push({ note: '流量过大，此期间省略了 ' + batch.dropped + ' 条数据（统计不受影响）' });
            if (!added.length) return;
            this.items.push(...added);
            const overflow = this.items.length - DATA_MAX;
            if (overflow > 0) this.items.splice(0, overflow);
            this.updateCounters();
            if (this.visible && !document.hidden) this.append(added); else this.dirty = true;
        }

        line(e) {
            if (e.note) {
                const n = el('div', 'ln note');
                n.appendChild(el('span', 'payload', e.note));
                return n;
            }
            const row = el('div', 'ln ' + e.dir);
            row.appendChild(el('span', 'ts', e.t));
            row.appendChild(el('span', 'dir', e.dir === 'rx' ? '←' : '→'));
            if (this.opts.showAddr && e.addr) row.appendChild(el('span', 'addr', e.addr));
            const p = el('span', 'payload');
            const shown = e.bytes.length > LINE_BYTES_MAX ? e.bytes.subarray(0, LINE_BYTES_MAX) : e.bytes;
            if (this.hex) p.textContent = toHex(shown); else renderText(shown, p);
            if (shown !== e.bytes) p.appendChild(el('span', 'esc', ' …（共 ' + e.bytes.length + ' 字节，仅显示前 ' + LINE_BYTES_MAX + ' 字节，复制/保存可获取完整内容）'));
            row.appendChild(p);
            row.appendChild(el('span', 'len', e.bytes.length + 'B'));
            return row;
        }

        // 只追加新行，超过上限从顶部移除：每批开销与批大小成正比，而不是与历史长度成正比
        append(entries) {
            const follow = this.follow.checked && nearBottom(this.view);
            this.emptyEl.hidden = true;
            const frag = document.createDocumentFragment();
            entries.forEach((e) => frag.appendChild(this.line(e)));
            this.view.appendChild(frag);
            let extra = this.view.childElementCount - 1 - DATA_MAX; // 1 为占位元素
            while (extra-- > 0) this.emptyEl.nextElementSibling.remove();
            if (follow) this.view.scrollTop = this.view.scrollHeight;
        }

        rerender() {
            while (this.view.lastElementChild !== this.emptyEl) this.view.lastElementChild.remove();
            this.emptyEl.hidden = this.items.length > 0;
            this.dirty = false;
            if (this.items.length) {
                const keep = this.follow.checked;
                this.append(this.items);
                if (keep) this.view.scrollTop = this.view.scrollHeight;
            }
        }

        show() { this.visible = true; if (this.dirty) this.rerender(); }
        hide() { this.visible = false; }

        clear() {
            this.items = [];
            this.stats = { rx: 0, tx: 0, rxN: 0, txN: 0 };
            this.updateCounters();
            this.rerender();
        }

        updateCounters() {
            const s = this.stats;
            this.countersEl.textContent = '收 ' + s.rxN + ' 包 / ' + formatBytes(s.rx) + ' · 发 ' + s.txN + ' 包 / ' + formatBytes(s.tx);
        }

        exportText() {
            return this.items.map((e) => {
                if (e.note) return e.note;
                return [e.t, e.dir === 'rx' ? '<-' : '->', this.opts.showAddr ? e.addr : '', bytesToPlain(e.bytes, this.hex)]
                    .filter(Boolean).join(' ');
            }).join('\n') + '\n';
        }

        payload() {
            const v = this.input.value;
            if (!v) return null;
            return this.mode === 'hex' ? { message: v, mode: 'hex' } : { message: v + (EOLS[this.eol.value] || ''), mode: 'text' };
        }

        async sendOnce() {
            const p = this.payload();
            if (!p) throw new Error('发送内容为空');
            await this.opts.send(p);
        }

        onSendClick() {
            if (this.loopTimer) { this.stopLoop(); return; }
            if (!this.input.value) { this.input.focus(); toast('发送内容为空', 'warn'); return; }
            if (this.loop.checked) { this.startLoop(); return; }
            withBusy(this.sendBtn, () => this.sendOnce()).catch((e) => fail(e, '发送失败'));
        }

        startLoop() {
            const ms = Math.max(10, Number(this.interval.value) || 1000);
            this.interval.value = ms;
            this.sendBtn.textContent = '停止循环';
            this.sendBtn.classList.add('is-stop');
            const tick = () => {
                this.sendOnce().then(() => {
                    if (this.loopTimer) this.loopTimer = setTimeout(tick, ms);
                }).catch((e) => { this.stopLoop(); fail(e, '循环发送已停止'); });
            };
            this.loopTimer = setTimeout(tick, 0);
        }

        stopLoop() {
            if (!this.loopTimer) return;
            clearTimeout(this.loopTimer);
            this.loopTimer = null;
            this.sendBtn.textContent = '发送';
            this.sendBtn.classList.remove('is-stop');
        }
    }

    // ===================== 状态展示 =====================
    function setPill(pill, text, kind) {
        pill.textContent = text;
        pill.title = text;
        pill.className = 'pill ' + ({ on: 'pill-on', err: 'pill-err', wait: 'pill-wait' }[kind] || 'pill-off');
    }

    function setToggle(btn, running, startText, stopText) {
        btn.textContent = running ? stopText : startText;
        btn.classList.toggle('is-stop', running);
    }

    // ===================== 客户端 =====================
    const client = {
        panel: null,
        state: null,

        init() {
            this.panel = new DataPanel($('[data-io="client"]'), {
                kind: 'client',
                showAddr: false,
                send: (p) => conn.request('client_send', p),
            });
            this.form = $('#client-form');
            this.host = $('#client-host');
            this.port = $('#client-port');
            this.proto = $('#client-protocol');
            this.btn = $('#client-toggle');
            this.form.addEventListener('submit', (e) => { e.preventDefault(); this.toggle(); });
        },

        running() { return this.state && this.state.status === 'running'; },

        toggle() {
            if (this.running()) {
                withBusy(this.btn, () => conn.request('client_disconnect')).catch((e) => fail(e, '断开失败'));
                return;
            }
            const badHost = markInvalid(this.host, !this.host.value.trim());
            const badPort = markInvalid(this.port, !validPort(this.port.value));
            if (badHost || badPort) { toast(badHost ? '请输入服务器地址' : '端口必须是 1-65535', 'warn'); return; }
            setPill($('#client-status'), '正在连接…', 'wait');
            withBusy(this.btn, () => conn.request('client_connect', {
                host: this.host.value.trim(), port: this.port.value.trim(), protocol: this.proto.value,
            }, 20000)).catch((e) => { this.apply(this.state); fail(e, '连接失败'); });
        },

        apply(c, fromState) {
            if (!c) return;
            const prev = this.state ? this.state.status : null;
            this.state = c;
            const running = c.status === 'running';
            if (fromState || running) {
                this.host.value = c.host;
                this.port.value = c.port;
                this.proto.value = c.protocol;
            }
            [this.host, this.port, this.proto].forEach((x) => { x.disabled = running; });
            setToggle(this.btn, running, '连接', '断开');
            const pill = $('#client-status');
            if (running) setPill(pill, '已连接 ' + c.host + ':' + c.port + (c.local_addr ? ' · 本地 ' + c.local_addr : ''), 'on');
            else if (c.status === 'error') setPill(pill, '连接失败：' + (c.error || ''), 'err');
            else setPill(pill, c.error ? '已断开：' + c.error : '未连接', 'off');
            if (!running) this.panel.stopLoop();

            if (fromState || prev === c.status) return;
            if (running) log('客户端已连接 ' + c.protocol + ' ' + c.host + ':' + c.port, 'success');
            else if (c.status === 'error') log('客户端连接失败：' + (c.error || ''), 'error');
            else if (prev === 'running') log('客户端已断开' + (c.error ? '：' + c.error : ''), c.error ? 'warn' : 'info');
        },
    };

    // ===================== 服务端 =====================
    const server = {
        panel: null,
        state: null,
        conns: new Map(),
        target: '',

        init() {
            this.panel = new DataPanel($('[data-io="server"]'), {
                kind: 'server',
                showAddr: true,
                send: (p) => conn.request('server_send', Object.assign({ target: this.target }, p)),
            });
            this.port = $('#server-port');
            this.proto = $('#server-protocol');
            this.btn = $('#server-toggle');
            this.list = $('#conn-list');
            $('#server-form').addEventListener('submit', (e) => { e.preventDefault(); this.toggle(); });
            this.list.addEventListener('change', (e) => {
                if (e.target.name === 'conn-target') { this.target = e.target.value; this.render(); }
            });
            this.list.addEventListener('click', (e) => {
                const b = e.target.closest('[data-kick]');
                if (!b) return;
                withBusy(b, () => conn.request('server_disconnect', { id: b.dataset.kick })).catch((err) => fail(err, '断开失败'));
            });
            this.render();
        },

        running() { return this.state && this.state.status === 'running'; },

        toggle() {
            if (this.running()) {
                withBusy(this.btn, () => conn.request('server_stop')).catch((e) => fail(e, '停止失败'));
                return;
            }
            if (markInvalid(this.port, !validPort(this.port.value))) { toast('端口必须是 1-65535', 'warn'); return; }
            withBusy(this.btn, () => conn.request('server_start', { port: this.port.value.trim(), protocol: this.proto.value }))
                .catch((e) => fail(e, '启动失败'));
        },

        apply(s, fromState) {
            if (!s) return;
            const prev = this.state ? this.state.status : null;
            this.state = s;
            const running = s.status === 'running';
            if (fromState || running) { this.port.value = s.port; this.proto.value = s.protocol; }
            [this.port, this.proto].forEach((x) => { x.disabled = running; });
            setToggle(this.btn, running, '启动', '停止');
            if (Array.isArray(s.connections)) this.setConns(s.connections);
            if (!running) { this.conns.clear(); this.panel.stopLoop(); }
            this.render();

            if (fromState || prev === s.status) return;
            if (running) log('服务端已启动 ' + s.protocol + ' 端口 ' + s.port, 'success');
            else if (s.status === 'error') log('服务端启动失败：' + (s.error || ''), 'error');
            else if (prev === 'running') log('服务端已停止', 'info');
        },

        setConns(list) {
            this.conns = new Map((list || []).map((c) => [c.id, c]));
        },

        open(ci) {
            if (!this.running()) return; // 停止过程中迟到的事件
            this.conns.set(ci.id, ci);
            log('客户端接入 ' + ci.protocol + ' ' + ci.address, 'info');
            this.render();
        },

        close(ci) {
            this.conns.delete(ci.id);
            log('客户端断开 ' + ci.address, 'info');
            if (this.target === ci.id) { this.target = ''; toast('选中的连接已断开，发送目标改为全部客户端', 'warn'); }
            this.render();
        },

        render() {
            const running = this.running();
            const pill = $('#server-status');
            if (running) setPill(pill, '监听 :' + this.state.port + ' (' + this.state.protocol + ') · ' + this.conns.size + ' 个连接', 'on');
            else if (this.state && this.state.status === 'error') setPill(pill, '启动失败：' + (this.state.error || ''), 'err');
            else setPill(pill, '未启动', 'off');
            $('#conn-count').textContent = this.conns.size;
            if (this.target && !this.conns.has(this.target)) this.target = '';

            const frag = document.createDocumentFragment();
            const item = (id, title, meta, kickable) => {
                const row = el('label', 'conn' + (this.target === id ? ' selected' : ''));
                const radio = el('input');
                radio.type = 'radio';
                radio.name = 'conn-target';
                radio.value = id;
                radio.checked = this.target === id;
                row.appendChild(radio);
                const info = el('div');
                info.appendChild(el('div', 'conn-addr', title));
                if (meta) info.appendChild(el('div', 'conn-meta', meta));
                row.appendChild(info);
                if (kickable) {
                    const b = el('button', 'btn btn-danger', '断开');
                    b.type = 'button';
                    b.dataset.kick = id;
                    row.appendChild(b);
                } else {
                    row.appendChild(el('span'));
                }
                frag.appendChild(row);
            };
            item('', '全部客户端', running ? this.conns.size + ' 个连接' : '服务端未启动', false);
            Array.from(this.conns.values())
                .sort((a, b) => Date.parse(a.connected_at) - Date.parse(b.connected_at))
                .forEach((c) => item(c.id, c.address,
                    c.protocol + ' · ↓' + formatBytes(c.rx_bytes) + ' ↑' + formatBytes(c.tx_bytes) + ' · ' + since(c.connected_at), true));
            this.list.replaceChildren(frag);

            const t = this.target && this.conns.get(this.target);
            this.panel.setTarget(t ? t.address : '全部客户端');
        },
    };

    // ===================== 端口转发 =====================
    const transfers = {
        rows: new Map(),   // id -> { row, refs, last: {bytes, at}, rate }
        data: [],
        editing: null,

        init() {
            this.list = $('#transfer-list');
            this.form = $('#transfer-form');
            this.f = {
                id: $('#tf-id'), name: $('#tf-name'), protocol: $('#tf-protocol'),
                localHost: $('#tf-local-host'), localPort: $('#tf-local-port'),
                targetHost: $('#tf-target-host'), targetPort: $('#tf-target-port'), autostart: $('#tf-autostart'),
            };
            this.form.addEventListener('submit', (e) => { e.preventDefault(); this.submit(); });
            $('#tf-cancel').addEventListener('click', () => this.resetForm());
            $('#tr-start-all').addEventListener('click', (e) => {
                withBusy(e.currentTarget, () => conn.request('transfer_start_all'))
                    .then((d) => toast('已启动 ' + (d && d.started || 0) + ' 个转发', 'success')).catch((err) => fail(err, '全部启动'));
            });
            $('#tr-stop-all').addEventListener('click', (e) => {
                withBusy(e.currentTarget, () => conn.request('transfer_stop_all'))
                    .then((d) => toast('已停止 ' + (d && d.stopped || 0) + ' 个转发', 'success')).catch((err) => fail(err, '全部停止'));
            });
            this.list.addEventListener('click', (e) => {
                const b = e.target.closest('[data-act]');
                if (!b) return;
                const id = b.closest('.tr-row').dataset.id;
                const t = this.data.find((x) => x.id === id);
                if (!t) return;
                if (b.dataset.act === 'toggle') {
                    const running = t.status === 'running';
                    withBusy(b, () => conn.request(running ? 'transfer_stop' : 'transfer_start', { id }))
                        .catch((err) => fail(err, (running ? '停止' : '启动') + '「' + t.name + '」失败'));
                } else if (b.dataset.act === 'edit') {
                    this.edit(t);
                } else if (b.dataset.act === 'delete') {
                    if (!confirm('删除转发「' + t.name + '」？运行中的连接会被断开。')) return;
                    withBusy(b, () => conn.request('transfer_delete', { id }))
                        .then(() => { log('已删除转发「' + t.name + '」', 'info'); if (this.editing === id) this.resetForm(); })
                        .catch((err) => fail(err, '删除失败'));
                }
            });
            this.render([]);
        },

        values() {
            const f = this.f;
            return {
                id: f.id.value, name: f.name.value.trim(), protocol: f.protocol.value,
                local_host: f.localHost.value.trim(), local_port: f.localPort.value.trim(),
                target_host: f.targetHost.value.trim(), target_port: f.targetPort.value.trim(),
                auto_start: f.autostart.checked,
            };
        },

        submit() {
            const v = this.values();
            const bad = [
                markInvalid(this.f.localPort, !validPort(v.local_port)) && '本地端口',
                markInvalid(this.f.targetHost, !v.target_host) && '目标地址',
                markInvalid(this.f.targetPort, !validPort(v.target_port)) && '目标端口',
            ].filter(Boolean);
            if (bad.length) { toast('请检查：' + bad.join('、'), 'warn'); return; }
            const editing = !!v.id;
            withBusy($('#tf-submit'), () => conn.request(editing ? 'transfer_update' : 'transfer_create', v))
                .then((d) => {
                    const name = v.name || (d && d.name) || '';
                    toast((editing ? '已保存「' : '已创建「') + name + '」', 'success');
                    log((editing ? '已修改转发「' : '已创建转发「') + name + '」', 'success');
                    this.resetForm();
                })
                .catch((err) => fail(err, editing ? '保存失败' : '创建失败'));
        },

        edit(t) {
            if (t.status === 'running') { toast('请先停止转发再编辑', 'warn'); return; }
            const f = this.f;
            f.id.value = t.id; f.name.value = t.name; f.protocol.value = t.protocol;
            f.localHost.value = t.local_host; f.localPort.value = t.local_port;
            f.targetHost.value = t.target_host; f.targetPort.value = t.target_port; f.autostart.checked = !!t.auto_start;
            this.editing = t.id;
            $('#transfer-form-title').textContent = '编辑转发';
            $('#tf-submit').textContent = '保存修改';
            $('#tf-cancel').hidden = false;
            this.rows.forEach((r, id) => r.row.classList.toggle('editing', id === t.id));
            f.name.focus();
        },

        resetForm() {
            const f = this.f;
            f.id.value = ''; f.name.value = ''; f.localPort.value = ''; f.targetPort.value = '';
            f.autostart.checked = false;
            Object.values(f).forEach((x) => x.removeAttribute && x.removeAttribute('aria-invalid'));
            this.editing = null;
            $('#transfer-form-title').textContent = '新建转发';
            $('#tf-submit').textContent = '创建转发';
            $('#tf-cancel').hidden = true;
            this.rows.forEach((r) => r.row.classList.remove('editing'));
        },

        makeRow(id) {
            const row = el('div', 'tr-row');
            row.dataset.id = id;
            const refs = {};
            const add = (parent, key, tag, cls) => { const e = el(tag, cls); refs[key] = e; parent.appendChild(e); return e; };
            add(row, 'dot', 'span', 'dot');
            const left = el('div');
            add(left, 'name', 'div', 'tr-name');
            const sub = el('div', 'tr-sub');
            add(sub, 'proto', 'span', 'tag');
            add(sub, 'auto', 'span', 'tag');
            refs.auto.textContent = '自动运行';
            left.appendChild(sub);
            row.appendChild(left);
            const routeCol = el('div', 'tr-route-col');
            add(routeCol, 'route', 'div', 'tr-route');
            row.appendChild(routeCol);
            add(row, 'metrics', 'div', 'tr-metrics');
            const actions = el('div', 'tr-actions');
            const btn = (act, cls, text) => { const b = el('button', 'btn btn-sm ' + cls, text); b.type = 'button'; b.dataset.act = act; actions.appendChild(b); return b; };
            refs.toggle = btn('toggle', 'btn-primary', '启动');
            refs.edit = btn('edit', 'btn-secondary', '编辑');
            btn('delete', 'btn-danger', '删除');
            row.appendChild(actions);
            add(row, 'err', 'div', 'tr-err');
            return { row, refs, last: null, rate: 0 };
        },

        // 按 id 增量更新：只改变化的文本，不重建 DOM，悬停/焦点状态得以保留
        render(list) {
            this.data = list || [];
            const seen = new Set();
            let running = 0, connsTotal = 0, bytesTotal = 0, rateTotal = 0;

            this.data.forEach((t, idx) => {
                seen.add(t.id);
                let r = this.rows.get(t.id);
                if (!r) { r = this.makeRow(t.id); this.rows.set(t.id, r); }
                const isRunning = t.status === 'running';
                r.rate = isRunning ? Number(t.rate) || 0 : 0; // 速率由后端每 2 秒采样计算

                const x = r.refs;
                x.dot.className = 'dot ' + t.status;
                x.dot.title = { running: '运行中', stopped: '已停止', error: '错误' }[t.status] || t.status;
                x.name.textContent = t.name;
                x.name.title = t.name;
                x.proto.textContent = t.protocol;
                x.auto.hidden = !t.auto_start;
                x.route.replaceChildren(el('b', null, hostPort(t.local_host, t.local_port)), document.createTextNode(' → '),
                    el('b', null, hostPort(t.target_host, t.target_port)));
                x.metrics.replaceChildren(document.createTextNode('连接 '), el('b', null, t.connections),
                    document.createTextNode(' · '), el('b', null, formatBytes(t.bytes_transferred)), el('br'),
                    el('b', null, isRunning ? formatRate(r.rate) : '—'));
                x.toggle.textContent = isRunning ? '停止' : '启动';
                x.toggle.className = 'btn btn-sm ' + (isRunning ? 'btn-secondary' : 'btn-primary');
                x.edit.disabled = isRunning;
                x.edit.title = isRunning ? '停止后才能编辑' : '';
                x.err.textContent = t.status === 'error' ? t.error : '';
                x.err.hidden = t.status !== 'error';
                r.row.classList.toggle('editing', this.editing === t.id);

                if (this.list.children[idx] !== r.row) this.list.insertBefore(r.row, this.list.children[idx] || null);
                if (isRunning) running++;
                connsTotal += Number(t.connections) || 0;
                bytesTotal += Number(t.bytes_transferred) || 0;
                rateTotal += r.rate;
            });
            this.rows.forEach((r, id) => { if (!seen.has(id)) { r.row.remove(); this.rows.delete(id); } });
            if (this.editing && !seen.has(this.editing)) this.resetForm();

            $('#transfer-empty').hidden = this.data.length > 0;
            $('#tr-total').textContent = this.data.length;
            $('#tr-running').textContent = running;
            $('#tr-conns').textContent = connsTotal;
            $('#tr-bytes').textContent = formatBytes(bytesTotal);
            $('#tr-rate').textContent = formatRate(rateTotal);
        },
    };

    function hostPort(h, p) { return (String(h).includes(':') ? '[' + h + ']' : h) + ':' + p; }

    // ===================== 端口检测 =====================
    const ports = {
        data: [],
        notes: [],
        loaded: false,
        selected: null,
        visible: false,
        timer: null,
        loading: false,

        init() {
            this.search = $('#ports-search');
            this.proto = $('#ports-proto');
            this.body = $('#ports-body');
            this.detail = $('#ports-detail');
            $('#ports-form').addEventListener('submit', (e) => {
                e.preventDefault();
                const q = this.search.value.trim();
                if (/^\d+$/.test(q)) {
                    if (!validPort(q)) { markInvalid(this.search, true); toast('端口必须是 1-65535', 'warn'); return; }
                    markInvalid(this.search, false);
                    this.query(Number(q));
                } else {
                    this.load($('#ports-query'));
                }
            });
            this.search.addEventListener('input', () => { markInvalid(this.search, false); this.render(); });
            this.proto.addEventListener('change', () => this.render());
            $('#ports-refresh').addEventListener('click', (e) => this.load(e.currentTarget));
            $('#ports-auto').addEventListener('change', () => this.schedule());
            this.body.addEventListener('click', (e) => {
                const tr = e.target.closest('tr[data-port]');
                if (tr) this.query(Number(tr.dataset.port));
            });
            this.detail.addEventListener('click', (e) => {
                const b = e.target.closest('[data-act]');
                if (!b) return;
                if (b.dataset.act === 'copy') {
                    copyText(b.dataset.cmd).then(() => toast('已复制：' + b.dataset.cmd, 'success'));
                } else if (b.dataset.act === 'kill' || b.dataset.act === 'force') {
                    this.kill(b, Number(b.dataset.pid), b.dataset.name, b.dataset.act === 'force');
                }
            });
            document.addEventListener('visibilitychange', () => this.schedule());
        },

        show() { this.visible = true; if (!this.loaded) this.load(); this.schedule(); },
        hide() { this.visible = false; this.schedule(); },

        schedule() {
            clearInterval(this.timer);
            this.timer = null;
            if (this.visible && !document.hidden && $('#ports-auto').checked) {
                this.timer = setInterval(() => this.load(null, true), 5000);
            }
        },

        load(btn, quiet) {
            if (this.loading) return Promise.resolve();
            this.loading = true;
            const run = () => conn.request('ports_list', {}, 30000).then((d) => {
                this.loaded = true;
                this.data = d.entries || [];
                this.notes = d.notes || [];
                this.at = new Date();
                this.render();
                if (this.selected) this.query(this.selected, true);
            }).catch((e) => { if (!quiet) fail(e, '端口扫描失败'); })
                .finally(() => { this.loading = false; });
            return btn ? withBusy(btn, run) : run();
        },

        filtered() {
            const q = this.search.value.trim().toLowerCase();
            const proto = this.proto.value;
            return this.data.filter((e) => {
                if (proto && e.proto !== proto) return false;
                if (!q) return true;
                if (/^\d+$/.test(q)) return String(e.port).startsWith(q) || String(e.pid) === q;
                return [e.process, e.command, e.user, e.guess, (e.addrs || []).join(' ')]
                    .some((x) => x && String(x).toLowerCase().includes(q));
            });
        },

        render() {
            const list = this.filtered();
            const frag = document.createDocumentFragment();
            list.forEach((e) => {
                const tr = el('tr');
                tr.dataset.port = e.port;
                if (e.port === this.selected) tr.className = 'selected';
                tr.appendChild(el('td', null, e.proto));
                tr.appendChild(el('td', 'num port', e.port));
                const addr = el('td', 'addr', (e.addrs || []).join(', '));
                addr.title = addr.textContent;
                tr.appendChild(addr);
                tr.appendChild(el('td', 'num', e.pid || '—'));
                const proc = el('td', 'proc');
                if (e.process) {
                    proc.textContent = e.process + (e.self ? '（本程序）' : '');
                } else {
                    proc.appendChild(el('span', 'unknown', e.guess ? '未知（可能是 ' + e.guess + '）' : '未知进程'));
                }
                proc.title = e.command || e.path || '';
                tr.appendChild(proc);
                tr.appendChild(el('td', null, e.user || ''));
                frag.appendChild(tr);
            });
            this.body.replaceChildren(frag);
            const empty = $('#ports-empty');
            empty.hidden = list.length > 0;
            empty.textContent = this.loaded ? (this.data.length ? '没有匹配的端口' : '未发现监听中的端口') : '正在扫描…';
            const tcp = this.data.filter((e) => e.proto === 'TCP').length;
            $('#ports-meta').textContent = this.loaded
                ? 'TCP ' + tcp + ' · UDP ' + (this.data.length - tcp) + (list.length !== this.data.length ? ' · 显示 ' + list.length : '') + ' · ' + stamp()
                : '';
            $('#ports-notes').textContent = this.notes.join('；');
        },

        query(port, quiet) {
            this.selected = port;
            $$('tr[data-port]', this.body).forEach((tr) => tr.classList.toggle('selected', Number(tr.dataset.port) === port));
            return conn.request('ports_query', { port }, 30000)
                .then((d) => { if (this.selected === port) this.renderDetail(d); })
                .catch((e) => { if (!quiet) fail(e, '查询端口 ' + port + ' 失败'); });
        },

        renderDetail(d) {
            const root = el('div');
            const head = el('div', 'pd-head');
            head.appendChild(el('h2', null, ':' + d.port));
            const busy = d.entries.length > 0;
            const pill = el('span', 'pill ' + (busy ? 'pill-wait' : 'pill-on'), busy ? '被占用 · ' + d.entries.length + ' 个进程' : '未发现监听');
            head.appendChild(pill);
            root.appendChild(head);
            if (d.guess) root.appendChild(el('div', 'muted', '常见用途：' + d.guess));

            if (!busy) {
                const p = el('p', 'hint', '没有进程在监听端口 ' + d.port + '。');
                root.appendChild(p);
                if (d.bind) {
                    const dl = el('dl', 'kv');
                    Object.keys(d.bind).forEach((k) => { dl.appendChild(el('dt', null, k + ' 绑定')); dl.appendChild(el('dd', null, d.bind[k])); });
                    root.appendChild(dl);
                }
            }

            d.entries.forEach((e) => {
                const box = el('div', 'pd-proc');
                const title = el('div', 'pd-proc-title');
                title.appendChild(el('span', null, e.process || '未知进程'));
                title.appendChild(el('span', 'tag', e.proto));
                if (e.self) title.appendChild(el('span', 'tag', '本程序'));
                box.appendChild(title);
                const dl = el('dl', 'kv');
                const kv = (k, v, cls) => { if (!v && v !== 0) return; dl.appendChild(el('dt', null, k)); dl.appendChild(el('dd', cls, v)); };
                kv('PID', e.pid || '无法获取');
                kv('用户', e.user);
                kv('监听地址', (e.addrs || []).join(', '));
                kv('程序', e.path);
                kv('命令行', e.command, 'cmdline');
                if (e.kill_cmd) kv('结束命令', e.kill_cmd + '    强制：' + e.force_cmd);
                if (!e.pid) kv('推测', e.guess ? '可能是 ' + e.guess + '（按常见端口推测）' : '进程属于其他用户或系统，需要管理员权限查看');
                box.appendChild(dl);

                if (e.pid) {
                    const actions = el('div', 'actions');
                    const btn = (act, cls, text, cmd) => {
                        const b = el('button', 'btn btn-sm ' + cls, text);
                        b.type = 'button';
                        b.dataset.act = act;
                        b.dataset.pid = e.pid;
                        b.dataset.name = e.process || 'PID ' + e.pid;
                        if (cmd) b.dataset.cmd = cmd;
                        if (e.self && act !== 'copy') { b.disabled = true; b.title = '不能结束 sokit-go 自身'; }
                        actions.appendChild(b);
                    };
                    btn('kill', 'btn-secondary', '结束进程');
                    btn('force', 'btn-danger', '强制结束');
                    btn('copy', 'btn-ghost', '复制结束命令', e.kill_cmd);
                    btn('copy', 'btn-ghost', '复制强制命令', e.force_cmd);
                    box.appendChild(actions);
                }
                root.appendChild(box);
            });

            if (d.commands && d.commands.length) {
                root.appendChild(el('div', 'pd-section', '终端命令'));
                const ul = el('ul', 'cmd-list');
                d.commands.forEach((c) => {
                    const li = el('li');
                    li.appendChild(el('span', 'muted', c.label));
                    const code = el('code', null, c.cmd);
                    code.title = c.cmd;
                    li.appendChild(code);
                    const b = el('button', 'btn btn-ghost btn-sm', '复制');
                    b.type = 'button';
                    b.dataset.act = 'copy';
                    b.dataset.cmd = c.cmd;
                    li.appendChild(b);
                    ul.appendChild(li);
                });
                root.appendChild(ul);
            }
            // 权限类提示只在确有未识别的进程、或未找到监听时显示（列表下方已有完整提示）
            if (d.notes && d.notes.length && (!busy || d.entries.some((e) => !e.pid))) {
                root.appendChild(el('p', 'hint', d.notes.join('；')));
            }
            this.detail.replaceChildren(root);
        },

        kill(btn, pid, name, force) {
            const port = this.selected;
            const how = force ? '强制结束' : '结束';
            if (!confirm(how + '进程「' + name + '」（PID ' + pid + '）？\n它正在占用端口 ' + port + '，未保存的数据可能丢失。')) return;
            withBusy(btn, () => conn.request('ports_kill', { port, pid, force }, 30000)).then((r) => {
                if (r.freed) {
                    toast('已' + how + ' ' + name + '，端口 ' + port + ' 已释放', 'success');
                    log('已' + how + '进程 ' + name + '（PID ' + pid + '），端口 ' + port + ' 已释放', 'success');
                } else {
                    toast('已发送' + how + '信号，但端口 ' + port + ' 仍被占用' + (force ? '' : '，可尝试强制结束'), 'warn');
                }
                this.load();
            }).catch((e) => fail(e, how + '失败'));
        },
    };

    // ===================== 工具 =====================
    const tools = {
        timer: null,
        interval: 1,
        visible: false,

        init() {
            const input = $('#convert-input'), output = $('#convert-output');
            const convert = (type, btn) => {
                if (!input.value) { toast('请先输入要转换的内容', 'warn'); return; }
                withBusy(btn, () => conn.request(type, { input: input.value }))
                    .then((d) => { output.value = d.result; }).catch((e) => fail(e, '转换失败'));
            };
            $('#convert-to-hex').addEventListener('click', (e) => convert('convert_ascii_to_hex', e.currentTarget));
            $('#convert-to-text').addEventListener('click', (e) => convert('convert_hex_to_ascii', e.currentTarget));
            $('#convert-swap').addEventListener('click', () => { input.value = output.value; output.value = ''; });
            $('#convert-clear').addEventListener('click', () => { input.value = ''; output.value = ''; });
            ['#convert-swap', '#convert-clear'].forEach((s) => $(s).classList.add('local'));
            $('#stats-reset').addEventListener('click', (e) => {
                withBusy(e.currentTarget, () => conn.request('reset_statistics')).then(() => this.refresh()).catch((err) => fail(err, '重置失败'));
            });
            $('#local-ip-list').addEventListener('click', (e) => {
                const b = e.target.closest('[data-copy]');
                if (b) copyText(b.dataset.copy).then(() => toast('已复制 ' + b.dataset.copy, 'success'));
            });
            document.addEventListener('visibilitychange', () => this.schedule());
        },

        show() { this.visible = true; this.schedule(); },
        hide() { this.visible = false; this.schedule(); },

        // 只在工具页可见且页面未隐藏时轮询统计
        schedule() {
            clearInterval(this.timer);
            this.timer = null;
            if (this.visible && !document.hidden && conn.online) {
                this.refresh();
                this.timer = setInterval(() => this.refresh(), Math.max(1, this.interval) * 1000);
            }
        },

        refresh() {
            conn.request('get_statistics').then((d) => {
                const t = d.total || {}, c = d.current || {};
                const set = (id, v) => { $(id).textContent = v; };
                set('#st-sent', formatBytes(t.bytes_sent));
                set('#st-recv', formatBytes(t.bytes_received));
                set('#st-send-rate', formatRate(c.send_rate || 0));
                set('#st-recv-rate', formatRate(c.receive_rate || 0));
                set('#st-psent', t.packets_sent || 0);
                set('#st-precv', t.packets_received || 0);
                set('#st-active', t.active_connections || 0);
                set('#st-total', t.total_connections || 0);
                set('#st-max', t.max_connections || 0);
                set('#st-uptime', formatDuration(d.uptime || 0));
            }).catch(() => { /* 断线时静默 */ });
        },

        setIPs(ips) {
            const list = $('#local-ip-list');
            const dl = $('#local-ips');
            const frag = document.createDocumentFragment();
            dl.replaceChildren(new Option('所有网卡', '0.0.0.0'), new Option('本机回环', '127.0.0.1'));
            Array.from(new Set(['127.0.0.1'].concat(ips || []))).forEach((ip) => {
                const li = el('li');
                li.appendChild(el('span', null, ip));
                const b = el('button', 'btn btn-ghost btn-sm local', '复制');
                b.type = 'button';
                b.dataset.copy = ip;
                li.appendChild(b);
                frag.appendChild(li);
                if (ip !== '127.0.0.1') dl.appendChild(new Option(ip, ip));
            });
            list.replaceChildren(frag);
        },
    };

    // ===================== 记事本 =====================
    const notepad = {
        init() {
            const ta = $('#notepad-content');
            this.ta = ta;
            this.name = store.get('notepad.name', '未命名');
            ta.value = store.get('notepad.content', '');
            let t;
            ta.addEventListener('input', () => {
                this.stats();
                clearTimeout(t);
                t = setTimeout(() => store.set('notepad.content', ta.value), 400);
            });
            $('#notepad-new').addEventListener('click', () => {
                if (ta.value && !confirm('清空当前内容并新建？')) return;
                ta.value = '';
                this.setName('未命名');
                store.set('notepad.content', '');
                this.stats();
            });
            $('#notepad-open').addEventListener('click', () => {
                const inp = el('input');
                inp.type = 'file';
                inp.accept = '.txt,.log,.json,.xml,.csv,.md,.ini,.conf,text/*';
                inp.onchange = () => {
                    const file = inp.files[0];
                    if (!file) return;
                    if (file.size > 10 * 1024 * 1024) { toast('文件超过 10MB，不适合在记事本中打开', 'warn'); return; }
                    const r = new FileReader();
                    r.onload = () => { ta.value = r.result; this.setName(file.name); store.set('notepad.content', ta.value); this.stats(); };
                    r.readAsText(file);
                };
                inp.click();
            });
            $('#notepad-save').addEventListener('click', () => this.save());
            $$('#notepad-new, #notepad-open, #notepad-save').forEach((b) => b.classList.add('local'));
            this.setName(this.name);
            this.stats();
        },
        setName(n) { this.name = n; $('#notepad-filename').textContent = n; store.set('notepad.name', n); },
        save() {
            const name = this.name && this.name !== '未命名' ? this.name : 'sokit-notes.txt';
            download(name, this.ta.value);
        },
        stats() {
            const v = this.ta.value;
            $('#notepad-stats').textContent = v.length + ' 字符 · ' + (v ? v.split('\n').length : 0) + ' 行';
        },
    };

    // ===================== 标签页与主题 =====================
    const TABS = ['transfer', 'client', 'server', 'ports', 'tools', 'notepad'];
    const hooks = {
        client: { show: () => client.panel.show(), hide: () => client.panel.hide() },
        server: { show: () => server.panel.show(), hide: () => server.panel.hide() },
        ports: { show: () => ports.show(), hide: () => ports.hide() },
        tools: { show: () => tools.show(), hide: () => tools.hide() },
    };
    let currentTab = null;
    let features = { transfer: true, client: true, server: true, tools: true, notepad: false, ports: false };

    function enabledTabs() { return TABS.filter((t) => features[t] !== false); }

    function setTab(name, focus) {
        const tabs = enabledTabs();
        const wanted = name;
        if (!tabs.includes(name)) name = tabs[0];
        if (!name) return;
        if (currentTab && hooks[currentTab]) hooks[currentTab].hide();
        currentTab = name;
        TABS.forEach((t) => {
            const btn = $('#tab-' + t);
            const on = t === name;
            btn.hidden = !tabs.includes(t);
            btn.setAttribute('aria-selected', on ? 'true' : 'false');
            btn.tabIndex = on ? 0 : -1;
            $('#panel-' + t).hidden = !on;
        });
        if (focus) $('#tab-' + name).focus();
        if (hooks[name]) hooks[name].show();
        // 请求的标签暂不可用（功能开关尚未从后端加载）时不覆盖，状态同步后会再次应用
        if (wanted !== name && wanted) return;
        store.set('tab', name);
        if (location.hash !== '#' + name) history.replaceState(null, '', '#' + name);
    }

    function initTabs() {
        const nav = $('.tabs');
        nav.addEventListener('click', (e) => { const b = e.target.closest('[data-tab]'); if (b) setTab(b.dataset.tab); });
        nav.addEventListener('keydown', (e) => {
            if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
            const tabs = enabledTabs();
            const i = tabs.indexOf(currentTab);
            setTab(tabs[(i + (e.key === 'ArrowRight' ? 1 : tabs.length - 1)) % tabs.length], true);
            e.preventDefault();
        });
        window.addEventListener('hashchange', () => setTab(location.hash.slice(1)));
        setTab(location.hash.slice(1) || store.get('tab', 'transfer'));
    }

    function initTheme() {
        const btn = $('#theme-toggle');
        const apply = (t) => {
            document.documentElement.setAttribute('data-theme', t);
            btn.textContent = t === 'dark' ? '☀ 浅色' : '☾ 深色';
        };
        apply(document.documentElement.getAttribute('data-theme') || 'dark');
        btn.addEventListener('click', () => {
            const next = document.documentElement.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
            apply(next);
            try { localStorage.setItem('sokit.theme', next); } catch (e) { /* 隐私模式等 */ }
        });
    }

    // ===================== 推送处理与启动 =====================
    function applyState(st) {
        features = Object.assign(features, st.features || {});
        if (st.data_dir) {
            $('#data-dir').textContent = st.data_dir;
            $('#data-dir-wrap').hidden = false;
        }
        tools.interval = st.stats_interval || 1;
        client.apply(st.client, true);
        server.apply(st.server, true);
        // 恢复刷新/重连前的收发记录
        client.panel.clear();
        client.panel.push({ items: st.client_history || [] });
        server.panel.clear();
        server.panel.push({ items: st.server_history || [] });
        transfers.render(st.transfers || []);
        setTab(location.hash.slice(1) || store.get('tab', currentTab));
        tools.schedule();
    }

    function initHandlers() {
        conn.on('client_status', (c) => client.apply(c));
        conn.on('server_status', (s) => server.apply(s));
        conn.on('server_conn_open', (ci) => server.open(ci));
        conn.on('server_conn_close', (ci) => server.close(ci));
        conn.on('server_conns', (d) => { server.setConns(d.connections); server.render(); });
        conn.on('client_data', (b) => client.panel.push(b));
        conn.on('server_data', (b) => server.panel.push(b));
        conn.on('transfer_list', (d) => transfers.render(d.transfers));
        conn.on('notice', (n) => {
            log(n.message, n.level === 'error' ? 'error' : n.level === 'warn' ? 'warn' : 'info');
            if (n.level === 'error') toast(n.message, 'error');
        });
        conn.onOpen(() => {
            log('已连接到后端', 'success');
            conn.request('get_state').then(applyState).catch((e) => fail(e, '同步状态失败'));
            conn.request('get_local_ips').then((d) => tools.setIPs(d.ips)).catch(() => {});
        });

        document.addEventListener('visibilitychange', () => {
            if (document.hidden) return;
            if (currentTab === 'client') client.panel.show();
            if (currentTab === 'server') server.panel.show();
        });
        document.addEventListener('keydown', (e) => {
            if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's' && currentTab === 'notepad') {
                e.preventDefault();
                notepad.save();
            }
        });
        $('#log-clear').addEventListener('click', (e) => {
            e.preventDefault();
            logList.replaceChildren();
            logCount.textContent = '0';
        });
        $('#log-clear').classList.add('local');
        $('#data-dir-copy').addEventListener('click', () => {
            copyText($('#data-dir').textContent).then(() => toast('已复制数据目录路径', 'success'));
        });
    }

    function init() {
        initTheme();
        client.init();
        server.init();
        transfers.init();
        ports.init();
        tools.init();
        notepad.init();
        initHandlers();
        initTabs();
        conn.connect();
    }

    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init); else init();
})();
