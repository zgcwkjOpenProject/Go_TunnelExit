// 客户端配置页的脚本，由页面模板注入

// 页面只提供影响隧道的参数
// 界面自身的监听地址、端口与路径前缀一律不放上页面，改了就失去访问地址
var FIELDS = [
  { key: 'serverHost', label: '服务端地址', type: 'text', hint: '填入服务器的公网或内网 IP' },
  { key: 'port', label: '隧道端口', type: 'int', hint: '必须与服务端一致' },
  { key: 'serverKey', label: '服务端公钥', type: 'pem', hint: '粘贴服务端运行目录 keys/public_key.pem 的整份内容，含首尾行；填错或留空会一直连不上' },
  { key: 'id', label: '客户端 ID', type: 'text', hint: '首次运行自动生成并保存，一般无需修改；服务端开启共享入口时，这个 ID 就是共享入口 SOCKS5 认证里的密码' },
  { key: 'name', label: '客户端名称', type: 'text', hint: '只写入服务端日志与节点记录，展示页不显示' },
  { key: 'poolSize', label: '空闲连接数', type: 'int', hint: '普通用户无需修改' }
];

// 配置输入框，键与接口字段对应
var inputs = {};

// 在页面上生成配置输入项
function buildForm() {
  var form = byId('form');
  FIELDS.forEach(function(field) {
    var label = document.createElement('label');
    label.textContent = field.label;
    label.setAttribute('for', 'f-' + field.key);

    // 公钥是多行 PEM 文本，用多行输入框
    var input = field.type === 'pem' ? document.createElement('textarea') : document.createElement('input');
    input.id = 'f-' + field.key;
    if (field.type === 'pem') {
      input.rows = 8;
      input.spellcheck = false;
    } else {
      input.type = field.type === 'int' ? 'number' : 'text';
    }
    if (field.type === 'int') {
      input.min = '1';
      input.max = '65535';
    }
    inputs[field.key] = input;

    var hint = document.createElement('div');
    hint.className = 'field-hint';
    hint.textContent = field.hint;

    form.appendChild(label);
    form.appendChild(input);
    form.appendChild(hint);
  });
}

// 把配置对象填进输入框
function fill(config) {
  FIELDS.forEach(function(field) {
    var value = config[field.key];
    inputs[field.key].value = (value === undefined || value === null) ? '' : String(value);
  });
}

// 从输入框读出配置对象
function collect() {
  var result = {};
  FIELDS.forEach(function(field) {
    var raw = inputs[field.key].value.trim();
    result[field.key] = field.type === 'int' ? (parseInt(raw, 10) || 0) : raw;
  });
  return result;
}

// 更新顶部状态提示
function setHint(text) {
  setText(byId('hint'), text);
}

// 展示操作结果
function setMessage(text, ok) {
  var node = byId('message');
  setText(node, text);
  var className = ok ? 'ok' : (text ? 'err' : '');
  if (node.className !== className) { node.className = className; }
}

// 读取当前配置
function loadConfig() {
  return fetch(BASE + 'api/config', { cache: 'no-store' })
    .then(function(response) {
      if (!response.ok) { throw new Error('读取失败，HTTP ' + response.status); }
      return response.json();
    })
    .then(function(config) {
      fill(config);
      setHint('已连接到本机进程');
    })
    .catch(function(err) {
      setHint('无法读取配置');
      setMessage(err.message, false);
    });
}

// 保存配置到文件
function saveConfig() {
  var button = byId('save');
  button.disabled = true;
  setMessage('正在保存…', true);
  fetch(BASE + 'api/config', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(collect())
  })
    .then(function(response) {
      if (!response.ok) {
        return response.text().then(function(text) {
          throw new Error(text.trim() || ('HTTP ' + response.status));
        });
      }
      return response.json();
    })
    .then(function(data) {
      setMessage(data.message || '配置已保存', true);
      return loadConfig();
    })
    .catch(function(err) {
      setMessage(err.message, false);
    })
    .finally(function() {
      button.disabled = false;
    });
}

// 日志正在请求时不再发新的请求
var logPending = false;

// 把日志尾部显示到页面上，内容没变时不打断滚动位置
function showLog(data) {
  var node = byId('log');
  var lines = data.lines || [];
  if (!lines.length) {
    setText(node, data.message || '暂无日志');
    if (node.className !== 'empty') { node.className = 'empty'; }
    return;
  }
  if (node.className !== '') { node.className = ''; }
  var text = lines.join('\n');
  if (node.textContent !== text) {
    node.textContent = text;
    node.scrollTop = node.scrollHeight;
  }
}

// 读取日志尾部
function loadLog() {
  if (logPending) { return; }
  logPending = true;
  fetch(BASE + 'api/log?lines=100', { cache: 'no-store' })
    .then(function(response) { return response.json(); })
    .then(showLog)
    .catch(function() {})
    .finally(function() { logPending = false; });
}

// 在配置与日志面板之间切换，同一时间只显示一个
function showPanel(name) {
  var config = name === 'config';
  byId('panel-config').hidden = !config;
  byId('panel-log').hidden = config;
  byId('tab-config').classList.toggle('active', config);
  byId('tab-log').classList.toggle('active', !config);
  if (!config) { loadLog(); }
}

buildForm();
byId('save').addEventListener('click', saveConfig);
byId('reload').addEventListener('click', function() {
  setMessage('', true);
  loadConfig();
  loadLog();
});
byId('tab-config').addEventListener('click', function() { showPanel('config'); });
byId('tab-log').addEventListener('click', function() { showPanel('log'); });
loadConfig();

// 日志随运行状态变化，只在其面板可见时刷新，避免打扰正在编辑的输入框
window.setInterval(function() {
  if (!byId('panel-log').hidden) { loadLog(); }
}, 5000);
