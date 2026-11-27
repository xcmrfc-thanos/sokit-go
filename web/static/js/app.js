// Sokit Web Application - Clean Version
(function () {
    'use strict';

    // 文档就绪函数
    function documentReady(callback) {
        if (document.readyState === 'loading') {
            document.addEventListener('DOMContentLoaded', callback);
        } else {
            callback();
        }
    }

    var SokitApp = {
        ws: null,
        currentTab: 'transfer',
        statsRefreshTimer: null,

        // 初始化应用
        init: function () {
            this.setupWebSocket();
            this.setupTabs();
            this.setupEventListeners();
            this.log('应用程序已启动', 'info');
        },

        // 设置WebSocket连接
        setupWebSocket: function () {
            var protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
            var wsUrl = protocol + '//' + location.host + '/ws';

            this.ws = new WebSocket(wsUrl);

            var self = this;
            this.ws.onopen = function () {
                self.updateConnectionStatus(true);
                self.log('WebSocket连接已建立', 'success');
                self.getLocalIPs();
                self.sendMessage('transfer_list', {});
                self.sendMessage('get_config', {});
            };

            this.ws.onmessage = function (event) {
                try {
                    var message = JSON.parse(event.data);
                    self.handleMessage(message);
                } catch (e) {
                    self.log('消息解析失败: ' + (e.message || '未知'), 'error');
                }
            };

            this.ws.onclose = function () {
                self.updateConnectionStatus(false);
                self.log('WebSocket连接已断开', 'warning');

                // 3秒后重连
                setTimeout(function () {
                    self.setupWebSocket();
                }, 3000);
            };

            this.ws.onerror = function () {
                self.log('WebSocket连接错误', 'error');
            };
        },

        // 处理WebSocket消息（对 message.data 做空值防护）
        handleMessage: function (message) {
            var data = message && message.data;
            if (!message || !message.type) return;

            switch (message.type) {
                case 'client_connected':
                    this.setStatus('client-status', '已连接');
                    this.toggleButtons('client-connect', 'client-disconnect');
                    this.log('客户端已连接', 'success');
                    break;

                case 'client_disconnected':
                    this.setStatus('client-status', '未连接');
                    this.toggleButtons('client-disconnect', 'client-connect');
                    this.log('客户端已断开', 'info');
                    break;

                case 'client_data_received':
                    if (data) this.appendDataBatch('client-receive-data', data, false);
                    break;

                case 'server_started':
                    this.setStatus('server-status', '运行中');
                    this.toggleButtons('server-start', 'server-stop');
                    this.log('服务器已启动', 'success');
                    break;

                case 'server_stopped':
                    this.setStatus('server-status', '已停止');
                    this.toggleButtons('server-stop', 'server-start');
                    this.clearConnections();
                    this.log('服务器已停止', 'info');
                    break;

                case 'server_client_connected':
                    if (data && data.address) {
                        this.addConnection(data.address);
                        this.log('新客户端连接: ' + data.address, 'success');
                    }
                    break;

                case 'server_client_disconnected':
                    if (data && data.address) {
                        this.removeConnection(data.address);
                        this.log('客户端断开: ' + data.address, 'info');
                    }
                    break;

                case 'server_data_received':
                    if (data) this.appendDataBatch('server-receive-data', data, true);
                    break;

                case 'transfer_started':
                    this.setStatus('transfer-status', '传输中');
                    this.toggleButtons('transfer-start', 'transfer-stop');
                    this.log('转发启动成功: ' + (data && data.name ? data.name : '数据传输已开始'), 'success');
                    this.refreshTransferList();
                    break;

                case 'transfer_stopped':
                    this.setStatus('transfer-status', '已停止');
                    this.toggleButtons('transfer-stop', 'transfer-start');
                    this.log('转发停止成功: ' + (data && data.name ? data.name : '数据传输已停止'), 'info');
                    this.refreshTransferList();
                    break;

                case 'local_ips':
                    if (data && Array.isArray(data.ips)) this.updateLocalIPs(data.ips);
                    break;

                case 'convert_result':
                    if (data) this.updateConvertResult(data.result, data.type);
                    break;

                case 'statistics':
                    if (data) this.updateStatistics(data);
                    break;

                case 'statistics_reset':
                    this.log('统计信息已重置', 'info');
                    this.refreshStatistics();
                    break;

                case 'transfer_created':
                    this.log('转发创建成功: ' + (data && data.name ? data.name : ''), 'success');
                    this.clearTransferForm();
                    this.refreshTransferList();
                    // 恢复创建按钮状态
                    var createButton = document.getElementById('create-transfer');
                    if (createButton) {
                        createButton.textContent = '创建转发';
                        createButton.disabled = false;
                    }
                    break;

                case 'transfer_create_failed':
                    this.log('转发创建失败: ' + (data && data.error ? data.error : '未知错误'), 'error');
                    // 恢复创建按钮状态
                    var createButton = document.getElementById('create-transfer');
                    if (createButton) {
                        createButton.textContent = '创建转发';
                        createButton.disabled = false;
                    }
                    break;

                case 'transfer_list':
                    if (data && data.transfers) this.updateTransferList(data.transfers);
                    break;

                case 'transfer_error':
                    this.log('转发错误: ' + (data && data.error ? data.error : '未知'), 'error');
                    this.refreshTransferList();
                    break;

                case 'config':
                    if (data) this.updateUI(data);
                    break;

                case 'error':
                    this.log('错误: ' + (data && data.message ? data.message : '未知'), 'error');
                    break;
            }
        },

        // 发送消息
        sendMessage: function (type, data) {
            if (this.ws && this.ws.readyState === WebSocket.OPEN) {
                this.ws.send(JSON.stringify({type: type, data: data}));
            } else {
                this.log('WebSocket未连接', 'error');
            }
        },

        // 设置标签页
        setupTabs: function () {
            var self = this;
            var tabBtns = document.querySelectorAll('.tab-btn');

            for (var i = 0; i < tabBtns.length; i++) {
                tabBtns[i].addEventListener('click', function () {
                    self.switchTab(this.getAttribute('data-tab'));
                });
            }
        },

        // 切换标签页
        switchTab: function (tabName) {
            if (!tabName) return;
            var tabBtn = document.querySelector('.tab-btn[data-tab="' + tabName + '"]');
            var panel = document.getElementById(tabName);
            if (!tabBtn || !panel) return;

            var tabBtns = document.querySelectorAll('.tab-btn');
            var tabPanels = document.querySelectorAll('.tab-panel');
            for (var i = 0; i < tabBtns.length; i++) {
                tabBtns[i].classList.remove('active');
            }
            for (var i = 0; i < tabPanels.length; i++) {
                tabPanels[i].classList.remove('active');
            }

            tabBtn.classList.add('active');
            panel.classList.add('active');
            if (this.statsRefreshTimer) {
                clearInterval(this.statsRefreshTimer);
                this.statsRefreshTimer = null;
            }
            if (tabName === 'tools') {
                var self = this;
                this.refreshStatistics();
                this.statsRefreshTimer = setInterval(function () {
                    self.refreshStatistics();
                }, 2000);
            }
            this.currentTab = tabName;
        },

        // 设置事件监听器
        setupEventListeners: function () {
            var self = this;

            // 主题切换
            this.bindClick('theme-toggle', function () {
                self.toggleTheme();
            });

            // 客户端
            this.bindClick('client-connect', function () {
                self.sendMessage('client_connect', {
                    host: self.getValue('client-host'),
                    port: self.getValue('client-port'),
                    protocol: self.getValue('client-protocol')
                });
            });

            this.bindClick('client-disconnect', function () {
                self.sendMessage('client_disconnect', {});
            });

            this.bindClick('client-send', function () {
                var data = self.getValue('client-send-data');
                if (data) {
                    self.sendMessage('client_send', {message: data});
                }
            });

            this.bindClick('client-clear', function () {
                self.clearData('client-receive-data');
            });

            // 服务器
            this.bindClick('server-start', function () {
                var port = self.getValue('server-port');
                var protocol = self.getValue('server-protocol');
                console.log('启动服务器，端口:', port, '协议:', protocol);
                self.sendMessage('server_start', {
                    port: port,
                    protocol: protocol
                });
            });

            this.bindClick('server-stop', function () {
                self.sendMessage('server_stop', {});
            });

            this.bindClick('server-send', function () {
                var data = self.getValue('server-send-data');
                if (data) {
                    self.sendMessage('server_send', {message: data});
                }
            });

            this.bindClick('server-clear', function () {
                self.clearData('server-receive-data');
            });

            // 传输 - 多实例管理
            this.bindClick('create-transfer', function () {
                var name = self.getValue('new-transfer-name');
                var localHost = self.getValue('new-local-host');
                var localPort = self.getValue('new-local-port');
                var targetHost = self.getValue('new-target-host');
                var targetPort = self.getValue('new-target-port');
                var protocol = self.getValue('new-transfer-protocol');

                if (!name || !localHost || !localPort || !targetHost || !targetPort) {
                    alert('请填写完整的转发配置');
                    return;
                }

                // 添加加载状态
                var createButton = document.getElementById('create-transfer');
                var originalText = createButton.textContent;
                createButton.textContent = '创建中...';
                createButton.disabled = true;

                // UDP转发现在已经支持

                self.sendMessage('transfer_create', {
                    name: name,
                    local_host: localHost,
                    local_port: parseInt(localPort),
                    target_host: targetHost,
                    target_port: parseInt(targetPort),
                    protocol: protocol
                });

                // 3秒后恢复按钮状态（防止后端处理超时）
                setTimeout(function() {
                    createButton.textContent = originalText;
                    createButton.disabled = false;
                }, 3000);
            });

            this.bindClick('refresh-transfers', function () {
                self.sendMessage('transfer_list', {});
            });

            this.bindClick('stop-all-transfers', function () {
                self.sendMessage('transfer_stop_all', {});
            });

            // 记事本
            this.bindClick('notepad-new', function () {
                self.setValue('notepad-content', '');
                self.updateNotepadStats();
            });

            this.bindClick('notepad-open', function () {
                // 创建文件输入元素
                var input = document.createElement('input');
                input.type = 'file';
                input.accept = '.txt,.log,.md,.js,.html,.css,.json,.xml,.csv';
                
                input.onchange = function(e) {
                    var file = e.target.files[0];
                    if (file) {
                        var reader = new FileReader();
                        reader.onload = function(e) {
                            var content = e.target.result;
                            self.setValue('notepad-content', content);
                            self.updateNotepadStats();
                            self.log('文件已打开: ' + file.name, 'success');
                        };
                        reader.readAsText(file, 'UTF-8');
                    }
                };
                
                input.click();
            });

            this.bindClick('notepad-save', function () {
                var content = self.getValue('notepad-content');
                if (content) {
                    // 创建下载链接
                    var blob = new Blob([content], { type: 'text/plain;charset=utf-8' });
                    var url = URL.createObjectURL(blob);
                    var a = document.createElement('a');
                    a.href = url;
                    a.download = 'notepad_' + new Date().toISOString().slice(0, 19).replace(/:/g, '-') + '.txt';
                    document.body.appendChild(a);
                    a.click();
                    document.body.removeChild(a);
                    URL.revokeObjectURL(url);
                    self.log('记事本内容已保存', 'success');
                } else {
                    alert('记事本内容为空，无法保存');
                }
            });

            this.bindClick('notepad-clear', function () {
                self.clearData('notepad-content');
            });

            // 日志
            this.bindClick('log-clear', function () {
                self.clearLog();
            });

            // 记事本统计
            this.bindInput('notepad-content', function () {
                self.updateNotepadStats();
            });

            // IP地址选择
            this.bindChange('new-local-host-select', function () {
                var selectedIP = self.getValue('new-local-host-select');
                if (selectedIP) {
                    self.setValue('new-local-host', selectedIP);
                }
            });

            // 工具标签页
            this.bindClick('convert-ascii-to-hex', function () {
                var input = self.getValue('convert-input');
                if (input) {
                    self.sendMessage('convert_ascii_to_hex', {input: input});
                }
            });

            this.bindClick('convert-hex-to-ascii', function () {
                var input = self.getValue('convert-input');
                if (input) {
                    self.sendMessage('convert_hex_to_ascii', {input: input});
                }
            });

            this.bindClick('convert-clear', function () {
                self.setValue('convert-input', '');
                self.setValue('convert-output', '');
            });

            this.bindClick('stats-refresh', function () {
                self.refreshStatistics();
            });

            this.bindClick('stats-reset', function () {
                self.sendMessage('reset_statistics', {});
            });
        },

        // 绑定点击事件
        bindClick: function (id, handler) {
            var element = document.getElementById(id);
            if (element) {
                element.addEventListener('click', handler);
            }
        },

        // 绑定输入事件
        bindInput: function (id, handler) {
            var element = document.getElementById(id);
            if (element) {
                element.addEventListener('input', handler);
            }
        },

        // 绑定change事件
        bindChange: function (id, handler) {
            var element = document.getElementById(id);
            if (element) {
                element.addEventListener('change', handler);
            }
        },

        // 工具方法
        getValue: function (id) {
            var element = document.getElementById(id);
            return element ? element.value : '';
        },

        setValue: function (id, value) {
            var element = document.getElementById(id);
            if (!element) return;
            if (element.tagName === 'INPUT' || element.tagName === 'TEXTAREA' || element.tagName === 'SELECT') {
                element.value = value !== undefined && value !== null ? value : '';
            } else {
                element.textContent = value !== undefined && value !== null ? value : '';
            }
        },

        setStatus: function (id, status) {
            var element = document.getElementById(id);
            if (element) {
                element.textContent = '状态: ' + status;
            }
        },

        toggleButtons: function (disableId, enableId) {
            var disableBtn = document.getElementById(disableId);
            var enableBtn = document.getElementById(enableId);

            if (disableBtn) disableBtn.disabled = true;
            if (enableBtn) enableBtn.disabled = false;
        },

        appendData: function (id, data) {
            this.appendLines(id, [data]);
        },

        // 服务端按实例批量推送：{items: [{time, address, data}], dropped}；兼容旧的单条格式
        appendDataBatch: function (id, msg, withAddress) {
            var items = msg.items || [msg];
            var lines = [];
            for (var i = 0; i < items.length; i++) {
                var it = items[i];
                var prefix = '[' + (it.time || '') + '] ' + (withAddress ? (it.address || '') + ': ' : '');
                lines.push(prefix + (it.data !== undefined ? it.data : ''));
            }
            if (msg.dropped > 0) {
                lines.push('[... 流量过大，已省略 ' + msg.dropped + ' 条数据 ...]');
            }
            this.appendLines(id, lines);
        },

        // 一批行只做一次拼接/裁剪/写回，避免每条数据都对整个文本框 split 一遍
        appendLines: function (id, newLines) {
            var element = document.getElementById(id);
            if (!element || newLines.length === 0) return;
            var maxLines = 2000;
            var newVal = element.value + newLines.join('\n') + '\n';
            var lines = newVal.split('\n');
            if (lines.length > maxLines) {
                newVal = lines.slice(-maxLines).join('\n');
            }
            element.value = newVal;
            element.scrollTop = element.scrollHeight;
        },

        clearData: function (id) {
            var element = document.getElementById(id);
            if (element) {
                element.value = '';
            }
        },

        // 连接管理
        addConnection: function (address) {
            var container = document.getElementById('connections-container');
            var connectionDiv = document.createElement('div');
            connectionDiv.className = 'connection-item';
            connectionDiv.setAttribute('data-address', address);
            connectionDiv.innerHTML = '<span>' + address + '</span><span class="connection-status active">活跃</span>';

            // 移除占位符
            if (container.children.length === 1 && container.children[0].tagName === 'P') {
                container.innerHTML = '';
            }

            container.appendChild(connectionDiv);
        },

        removeConnection: function (address) {
            var container = document.getElementById('connections-container');
            var connectionEl = container.querySelector('[data-address="' + address + '"]');

            if (connectionEl) {
                container.removeChild(connectionEl);
            }

            // 如果没有连接了，显示占位符
            if (container.children.length === 0) {
                container.innerHTML = '<p>暂无客户端连接</p>';
            }
        },

        clearConnections: function () {
            var container = document.getElementById('connections-container');
            container.innerHTML = '<p>暂无客户端连接</p>';
        },

        // 更新连接状态
        updateConnectionStatus: function (connected) {
            var statusEl = document.getElementById('connection-status');
            if (connected) {
                statusEl.textContent = '已连接';
                statusEl.classList.add('connected');
            } else {
                statusEl.textContent = '未连接';
                statusEl.classList.remove('connected');
            }
        },

        // 更新记事本统计
        updateNotepadStats: function () {
            var content = this.getValue('notepad-content');
            var charCount = content.length;
            var lineCount = content.split('\n').length;

            var statsEl = document.getElementById('notepad-stats');
            if (statsEl) {
                statsEl.textContent = '字符数: ' + charCount + ' | 行数: ' + lineCount;
            }
        },

        // 日志记录（最多保留 500 条，防止长时间运行内存暴涨）
        log: function (message, type) {
            var logContainer = document.getElementById('log-container');
            if (!logContainer) return;
            var logEntry = document.createElement('div');
            logEntry.className = 'log-entry ' + (type || 'info');

            var timestamp = new Date().toLocaleTimeString();
            logEntry.innerHTML = '<span class="log-timestamp">' + timestamp + '</span>' + this.escapeHtml(String(message));

            logContainer.appendChild(logEntry);
            var maxEntries = 500;
            while (logContainer.children.length > maxEntries) {
                logContainer.removeChild(logContainer.firstChild);
            }
            logContainer.scrollTop = logContainer.scrollHeight;
        },

        // 清空日志
        clearLog: function () {
            var logContainer = document.getElementById('log-container');
            logContainer.innerHTML = '';
        },

        // 更新本机IP地址列表
        updateLocalIPs: function (ips) {
            var select = document.getElementById('new-local-host-select');
            if (!select) return;

            // 清空现有选项（保留第一个默认选项）
            select.innerHTML = '<option value="">选择IP地址...</option>';

            // 添加IP地址选项
            for (var i = 0; i < ips.length; i++) {
                var option = document.createElement('option');
                option.value = ips[i];
                option.textContent = ips[i] + (ips[i] === '127.0.0.1' ? ' (本地回环)' : '');
                select.appendChild(option);
            }
        },

        // 获取本机IP地址
        getLocalIPs: function () {
            this.sendMessage('get_local_ips', {});
        },

        // 更新数据转换结果
        updateConvertResult: function (result, type) {
            this.setValue('convert-output', result);
            this.log('数据转换完成: ' + type, 'success');
        },

        // 更新统计信息
        updateStatistics: function (data) {
            if (!data) return;
            var current = data.current || {};
            var total = data.total || {};

            this.updateStatElement('stat-bytes-sent', this.formatBytes(current.bytes_sent || 0));
            this.updateStatElement('stat-bytes-received', this.formatBytes(current.bytes_received || 0));
            this.updateStatElement('stat-send-rate', this.formatRate(current.send_rate || 0));
            this.updateStatElement('stat-receive-rate', this.formatRate(current.receive_rate || 0));
            this.updateStatElement('stat-active-connections', current.active_conns !== undefined ? current.active_conns : 0);
            this.updateStatElement('stat-total-connections', total.total_connections !== undefined ? total.total_connections : 0);
            this.updateStatElement('stat-uptime', this.formatDuration(total.uptime !== undefined ? total.uptime : 0));
        },

        // 更新统计元素
        updateStatElement: function (id, value) {
            var element = document.getElementById(id);
            if (element) {
                element.textContent = value;
                element.classList.add('updated');
                setTimeout(function () {
                    element.classList.remove('updated');
                }, 300);
            }
        },

        // 刷新统计信息
        refreshStatistics: function () {
            this.sendMessage('get_statistics', {});
        },

        // 格式化字节数
        formatBytes: function (bytes) {
            if (bytes === 0) return '0 B';
            var k = 1024;
            var sizes = ['B', 'KB', 'MB', 'GB'];
            var i = Math.floor(Math.log(bytes) / Math.log(k));
            return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
        },

        // 格式化传输速率
        formatRate: function (bytesPerSecond) {
            return this.formatBytes(bytesPerSecond) + '/s';
        },

        // 格式化持续时间
        formatDuration: function (seconds) {
            if (seconds < 60) {
                return Math.round(seconds) + 's';
            } else if (seconds < 3600) {
                return Math.round(seconds / 60) + 'm';
            } else if (seconds < 86400) {
                return Math.round(seconds / 3600) + 'h';
            } else {
                return Math.round(seconds / 86400) + 'd';
            }
        },

        // 转发管理相关函数
        clearTransferForm: function () {
            this.setValue('new-transfer-name', '');
            this.setValue('new-local-host', '127.0.0.1');
            this.setValue('new-local-port', '8080');
            this.setValue('new-target-host', '127.0.0.1');
            this.setValue('new-target-port', '8081');
            this.setValue('new-transfer-protocol', 'TCP');
        },

        refreshTransferList: function () {
            this.sendMessage('transfer_list', {});
        },

        updateTransferList: function (transfers) {
            console.log('更新转发列表:', transfers);
            var container = document.getElementById('transfer-list-container');
            if (!container) {
                console.error('找不到transfer-list-container元素');
                return;
            }

            if (!transfers || transfers.length === 0) {
                console.log('转发列表为空');
                container.innerHTML = '<div class="transfer-list"><div class="empty-state"><p>暂无转发服务</p><p>请在左侧创建新的转发服务</p></div></div>';
                this.updateTransferStats(0, 0, 0, 0);
                return;
            }

            var html = '';
            var totalTransfers = transfers.length;
            var runningTransfers = 0;
            var totalConnections = 0;
            var totalBytes = 0;

            for (var i = 0; i < transfers.length; i++) {
                var transfer = transfers[i];
                var isRunning = transfer.status === 'running';
                if (isRunning) runningTransfers++;
                totalConnections += transfer.connections || 0;
                totalBytes += transfer.bytes_transferred || 0;

                html += '<div class="transfer-item ' + (isRunning ? 'running' : (transfer.status === 'error' ? 'error' : '')) + '">';
                html += '<div class="transfer-header">';
                html += '<div class="transfer-name">' + this.escapeHtml(transfer.name) + '</div>';
                html += '<div class="transfer-status ' + transfer.status + '">' + this.getStatusText(transfer.status) + '</div>';
                html += '</div>';
                if (transfer.status === 'error' && transfer.error) {
                    html += '<div class="transfer-error">';
                    html += '<span class="error-message">' + this.escapeHtml(transfer.error) + '</span>';
                    html += '</div>';
                }
                html += '<div class="transfer-info">';
                html += '<div class="transfer-info-item">';
                html += '<span class="transfer-info-label">本地监听:</span>';
                html += '<span>' + transfer.local_host + ':' + transfer.local_port + '</span>';
                html += '</div>';
                html += '<div class="transfer-info-item">';
                html += '<span class="transfer-info-label">目标地址:</span>';
                html += '<span>' + transfer.target_host + ':' + transfer.target_port + '</span>';
                html += '</div>';
                html += '<div class="transfer-info-item">';
                html += '<span class="transfer-info-label">连接数:</span>';
                html += '<span>' + (transfer.connections || 0) + '</span>';
                html += '</div>';
                html += '<div class="transfer-info-item">';
                html += '<span class="transfer-info-label">传输字节:</span>';
                html += '<span>' + this.formatBytes(transfer.bytes_transferred || 0) + '</span>';
                html += '</div>';
                html += '</div>';
                html += '<div class="transfer-actions">';
                if (isRunning) {
                    html += '<button class="btn btn-secondary" onclick="SokitApp.stopTransfer(\'' + transfer.id + '\')">停止</button>';
                } else {
                    html += '<button class="btn btn-primary" onclick="SokitApp.startTransfer(\'' + transfer.id + '\')">启动</button>';
                }
                html += '<button class="btn btn-secondary" onclick="SokitApp.deleteTransfer(\'' + transfer.id + '\')">删除</button>';
                html += '</div>';
                html += '</div>';
            }

            container.innerHTML = '<div class="transfer-list">' + html + '</div>';
            this.updateTransferStats(totalTransfers, runningTransfers, totalConnections, totalBytes);
        },

        updateTransferStats: function (total, running, connections, bytes) {
            this.setValue('total-transfers', total);
            this.setValue('running-transfers', running);
            this.setValue('total-connections', connections);
            this.setValue('total-bytes', this.formatBytes(bytes));
        },

        startTransfer: function (id) {
            this.sendMessage('transfer_start', { id: id });
        },

        stopTransfer: function (id) {
            this.sendMessage('transfer_stop', { id: id });
        },

        deleteTransfer: function (id) {
            if (confirm('确定要删除这个转发吗？')) {
                this.sendMessage('transfer_delete', { id: id });
            }
        },

        getStatusText: function (status) {
            switch (status) {
                case 'running': return '运行中';
                case 'stopped': return '已停止';
                case 'error': return '错误';
                default: return '未知';
            }
        },

        escapeHtml: function (text) {
            var map = {
                '&': '&amp;',
                '<': '&lt;',
                '>': '&gt;',
                '"': '&quot;',
                "'": '&#039;'
            };
            return text.replace(/[&<>"']/g, function (m) { return map[m]; });
        },

        // 根据配置更新UI
        updateUI: function (config) {
            if (!config) return;
            var enabledFeatures = config.enabled_features || {};
            
            // 获取所有标签按钮和面板
            var tabs = ['transfer', 'client', 'server', 'tools', 'notepad'];
            var hasVisibleTabs = false;
            var firstVisibleTab = null;
            
            for (var i = 0; i < tabs.length; i++) {
                var tab = tabs[i];
                var isEnabled = enabledFeatures[tab];
                
                // 显示/隐藏标签按钮
                var tabBtn = document.querySelector('[data-tab="' + tab + '"]');
                if (tabBtn) {
                    tabBtn.style.display = isEnabled ? 'inline-flex' : 'none';
                }
                
                // 显示/隐藏面板
                var panel = document.getElementById(tab);
                if (panel) {
                    if (!isEnabled) {
                        panel.style.display = 'none';
                        panel.classList.remove('active');
                    } else {
                        if (!hasVisibleTabs) {
                            firstVisibleTab = tab;
                            hasVisibleTabs = true;
                        }
                    }
                }
            }
            
            // 确保至少有一个标签是激活的
            if (firstVisibleTab) {
                this.showTab(firstVisibleTab);
            }
            
            // 更新性能配置
            var transferConfig = config.transfer_config;
            if (transferConfig) {
                this.log('转发配置加载: 缓冲区大小 ' + transferConfig.BufferSize + ' 字节, 最大连接数 ' + transferConfig.MaxConnections, 'info');
            }
        },

        // 显示指定标签
        showTab: function (tabName) {
            this.currentTab = tabName;
            
            // 更新标签按钮状态
            var tabButtons = document.querySelectorAll('.tab-btn');
            for (var i = 0; i < tabButtons.length; i++) {
                var btn = tabButtons[i];
                if (btn.getAttribute('data-tab') === tabName) {
                    btn.classList.add('active');
                } else {
                    btn.classList.remove('active');
                }
            }
            
            // 更新面板状态
            var panels = document.querySelectorAll('.tab-panel');
            for (var i = 0; i < panels.length; i++) {
                var panel = panels[i];
                if (panel.id === tabName) {
                    panel.classList.add('active');
                } else {
                    panel.classList.remove('active');
                }
            }
        },

        // 切换主题
        toggleTheme: function () {
            var body = document.body;
            var themeToggle = document.getElementById('theme-toggle');
            
            if (body.classList.contains('light-theme')) {
                // 切换到深色主题
                body.classList.remove('light-theme');
                themeToggle.textContent = '浅色主题';
                this.log('主题已切换为深色', 'info');
            } else {
                // 切换到浅色主题
                body.classList.add('light-theme');
                themeToggle.textContent = '深色主题';
                this.log('主题已切换为浅色', 'info');
            }
        }
    };

    // 启动应用
    documentReady(function () {
        SokitApp.init();
    });

    // 全局导出
    window.SokitApp = SokitApp;
})(); 