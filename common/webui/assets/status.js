// 服务端展示页的脚本，由页面模板注入

// 补足两位数字
function pad(value) {
  return value < 10 ? '0' + value : String(value);
}

// 把时间格式化成便于阅读的文本，零值表示从未在线
function formatTime(value) {
  if (!value || value.indexOf('0001-') === 0) { return '—'; }
  var date = new Date(value);
  if (isNaN(date.getTime())) { return '—'; }
  return date.getFullYear() + '-' + pad(date.getMonth() + 1) + '-' + pad(date.getDate()) +
    ' ' + pad(date.getHours()) + ':' + pad(date.getMinutes());
}

// 统计并填充顶部汇总卡片
function renderSummary(items) {
  var online = 0;
  var streams = 0;
  var up = 0;
  var down = 0;
  items.forEach(function(item) {
    if (item.state === 'online') { online += 1; }
    streams += item.activeStreams || 0;
    up += Number(item.up) || 0;
    down += Number(item.down) || 0;
  });
  setText(byId('stat-online'), String(online));
  // 非在线状态一律计入离线
  setText(byId('stat-offline'), String(items.length - online));
  setText(byId('stat-streams'), String(streams));
  setText(byId('stat-up'), formatBytes(up));
  setText(byId('stat-down'), formatBytes(down));
}

// 列表列定义，键与接口字段对应
var NODE_COLUMNS = [
  ['port', 'SOCKS5 端口'],
  ['region', '归属地'],
  ['state', '状态'],
  ['up', '上行'],
  ['down', '下行'],
  ['streams', '活动连接'],
  ['total', '累计连接'],
  ['lastSeen', '最近在线']
];

// 按端口缓存的列表行
var nodeRows = new Map();

// 上次渲染的行顺序
var rowSignature = null;

// 新建一个节点行并记住各单元格
function makeRow() {
  var row = document.createElement('tr');
  var cells = {};
  NODE_COLUMNS.forEach(function(column) {
    var cell = document.createElement('td');
    cell.setAttribute('data-label', column[1]);
    cells[column[0]] = cell;
    row.appendChild(cell);
  });
  return { row: row, cells: cells, state: '' };
}

// 用节点数据更新一行，状态变化时才重建徽标
function fillRow(entry, item) {
  var cells = entry.cells;
  setText(cells.port, String(item.port));
  setText(cells.region, item.region || '未知地区');
  setText(cells.up, formatBytes(item.up));
  setText(cells.down, formatBytes(item.down));
  setText(cells.streams, String(item.activeStreams || 0));
  setText(cells.total, String(item.totalStreams || 0));
  setText(cells.lastSeen, formatTime(item.lastSeen));
  if (entry.state !== item.state) {
    entry.state = item.state;
    cells.state.textContent = '';
    cells.state.appendChild(stateBadge(item.state));
  }
}

// 没有节点时显示的占位行
function makeEmptyRow() {
  var row = document.createElement('tr');
  var cell = document.createElement('td');
  cell.className = 'empty';
  cell.colSpan = NODE_COLUMNS.length;
  cell.textContent = '暂无节点接入，客户端上线后这里会自动出现。';
  row.appendChild(cell);
  return row;
}

// 渲染节点列表，行按端口复用，只在顺序变化时重排
function renderNodes(items) {
  var body = byId('nodes');
  var holder = body.closest('.nodes');
  // 列表在宽屏下内部滚动，重绘时保留原来的滚动位置
  var top = holder ? holder.scrollTop : 0;

  var live = new Set();
  var rows = items.map(function(item) {
    var entry = nodeRows.get(item.port);
    if (!entry) {
      entry = makeRow();
      nodeRows.set(item.port, entry);
    }
    fillRow(entry, item);
    live.add(item.port);
    return entry.row;
  });
  nodeRows.forEach(function(entry, port) {
    if (!live.has(port)) { nodeRows.delete(port); }
  });

  var signature = Array.from(live).join(',');
  if (signature !== rowSignature) {
    rowSignature = signature;
    body.textContent = '';
    if (!rows.length) {
      body.appendChild(makeEmptyRow());
    } else {
      var fragment = document.createDocumentFragment();
      rows.forEach(function(row) { fragment.appendChild(row); });
      body.appendChild(fragment);
    }
  }
  if (holder) { holder.scrollTop = top; }
}

// SVG 命名空间，动态创建标记时必须显式指定
var SVG_NS = 'http://www.w3.org/2000/svg';

// 世界地图自身的宽高比，也是窄屏下的视野比例
var MAP_RATIO = WORLD_MAP.height / WORLD_MAP.width;

// 视野比例下限，窗口又宽又矮时宁可上下裁掉一些
var MAP_ASPECT_MIN = MAP_RATIO / 1.5;

// 空间极度不足时的地图高度下限
var MAP_MIN_HEIGHT = 70;

// 缩放范围下限与上限，下限随视野比例抬高
var MAP_ZOOM_MIN = 1;
var MAP_ZOOM_MAX = 8;

// 中国默认视野在省份包围盒外多留的余量
var MAP_CHINA_MARGIN = 1.35;

// 地图当前缩放倍数、中心点与视野宽高比
var mapZoom = 1;
var mapCenter = [WORLD_MAP.width / 2, WORLD_MAP.height / 2];
var mapAspect = MAP_RATIO;

// 是否已应用过中国默认视野
var mapStarted = false;

// 当前显示速率的落点，悬停优先预览
var mapHover = null;
var mapSelected = null;
var mapGroups = [];

// 最近一次渲染用的节点数据，尺寸或面板变化后据此重绘
var lastItems = [];

// 三个状态的优先级，同一落点有多个节点时按最差的状态上色
function stateRank(state) {
  if (state === 'online') { return 0; }
  if (state === 'establishing') { return 1; }
  return 2;
}

// 把节点按落点键聚合，返回落点分组与无法定位的节点数
function groupByPlace(items) {
  var groups = {};
  var unknown = 0;
  items.forEach(function(item) {
    var point = item.place ? WORLD_MAP.places[item.place] : null;
    if (!point) {
      unknown += 1;
      return;
    }
    var group = groups[item.place];
    if (!group) {
      group = { point: point, nodes: [] };
      groups[item.place] = group;
    }
    group.nodes.push(item);
  });
  return { groups: groups, unknown: unknown };
}

// 汇总一个落点内节点的最差状态与实时速率
function summarize(group) {
  var summary = { state: 'offline', speed: 0 };
  group.nodes.forEach(function(item) {
    if (stateRank(item.state) < stateRank(summary.state)) { summary.state = item.state; }
    summary.speed += (Number(item.upSpeed) || 0) + (Number(item.downSpeed) || 0);
  });
  return summary;
}

// 缩放下限，视野比例大于世界地图比例时抬高以保证底图铺满画布
function mapZoomMin() {
  return Math.max(MAP_ZOOM_MIN, mapAspect / MAP_RATIO);
}

// 中国区域的默认视野
function chinaView() {
  // 按省份落点扫出包围盒
  var bounds = null;
  WORLD_MAP.provinces.forEach(function(name) {
    var point = WORLD_MAP.places[name];
    if (!point) { return; }
    if (!bounds) {
      bounds = [point[0], point[1], point[0], point[1]];
      return;
    }
    bounds[0] = Math.min(bounds[0], point[0]);
    bounds[1] = Math.min(bounds[1], point[1]);
    bounds[2] = Math.max(bounds[2], point[0]);
    bounds[3] = Math.max(bounds[3], point[1]);
  });
  if (!bounds) {
    return { zoom: mapZoomMin(), center: [WORLD_MAP.width / 2, WORLD_MAP.height / 2] };
  }
  // 宽或高哪个更占视野就按它决定缩放，四周留出一圈邻国作参照
  var span = Math.max(bounds[2] - bounds[0], (bounds[3] - bounds[1]) / mapAspect) * MAP_CHINA_MARGIN;
  return {
    zoom: Math.min(Math.max(WORLD_MAP.width / span, mapZoomMin()), MAP_ZOOM_MAX),
    center: [(bounds[0] + bounds[2]) / 2, (bounds[1] + bounds[3]) / 2]
  };
}

// 当前缩放与中心点对应的视口
function mapView() {
  // 缩放低于下限时按下限取值，中心点夹在底图内拖不出空白
  var zoom = Math.max(mapZoom, mapZoomMin());
  var span = WORLD_MAP.width / zoom;
  var height = span * mapAspect;
  mapCenter[0] = Math.min(Math.max(mapCenter[0], span / 2), WORLD_MAP.width - span / 2);
  mapCenter[1] = Math.min(Math.max(mapCenter[1], height / 2), WORLD_MAP.height - height / 2);
  return [mapCenter[0] - span / 2, mapCenter[1] - height / 2, span, height];
}

// 锚点缩放
function zoomMap(zoom, anchor) {
  var next = Math.min(Math.max(zoom, mapZoomMin()), MAP_ZOOM_MAX);
  // 缩放前后锚点在屏幕上的位置不变
  var point = anchor || mapCenter;
  var ratio = mapZoom / next;
  mapCenter = [
    point[0] + (mapCenter[0] - point[0]) * ratio,
    point[1] + (mapCenter[1] - point[1]) * ratio
  ];
  mapZoom = next;
  renderMap(lastItems);
}

// 把屏幕坐标换算成底图坐标
function toWorld(canvas, view, x, y) {
  var rect = canvas.getBoundingClientRect();
  return [
    view[0] + (x - rect.left) * view[2] / rect.width,
    view[1] + (y - rect.top) * view[3] / rect.height
  ];
}

// 屏幕坐标命中最接近的落点，圆点很小所以放宽到圆点半径的几倍
function hitGroup(x, y) {
  var canvas = byId('map-canvas');
  if (!canvas.clientWidth) { return null; }
  var view = mapView();
  var point = toWorld(canvas, view, x, y);
  var px = view[2] / canvas.clientWidth;
  var found = null;
  var nearest = Infinity;
  mapGroups.forEach(function(entry) {
    var dx = entry.group.point[0] - point[0];
    var dy = entry.group.point[1] - point[1];
    var distance = Math.sqrt(dx * dx + dy * dy);
    if (distance > Math.max(entry.radius * 2.5, px * 14)) { return; }
    if (distance < nearest) { nearest = distance; found = entry.key; }
  });
  return found;
}

// 滚轮缩放、拖动平移与双指捏合只绑定一次，指针事件同时覆盖鼠标与触摸
function bindMap() {
  var box = byId('map');
  if (box.getAttribute('data-bound')) { return; }
  box.setAttribute('data-bound', '1');
  var canvas = byId('map-canvas');

  box.addEventListener('wheel', function(event) {
    event.preventDefault();
    var view = mapView();
    zoomMap(mapZoom * (event.deltaY < 0 ? 1.25 : 0.8), toWorld(canvas, view, event.clientX, event.clientY));
  }, { passive: false });

  var pointers = {};
  var drag = null;

  // 按当前按下的点数重建拖动基准，单指记起点，双指记间距与中点
  function begin() {
    var ids = Object.keys(pointers);
    var view = mapView();
    drag = null;
    if (ids.length === 1) {
      drag = { view: view, center: mapCenter.slice(), x: pointers[ids[0]].x, y: pointers[ids[0]].y };
    } else if (ids.length > 1) {
      var first = pointers[ids[0]];
      var second = pointers[ids[1]];
      var mid = [(first.x + second.x) / 2, (first.y + second.y) / 2];
      drag = {
        view: view, center: mapCenter.slice(), zoom: mapZoom, mid: mid,
        distance: Math.hypot(first.x - second.x, first.y - second.y) || 1,
        anchor: toWorld(canvas, view, mid[0], mid[1])
      };
    }
  }

  // 双指时按间距倍数缩放，再跟随中点位移平移
  function pinch() {
    var ids = Object.keys(pointers);
    var first = pointers[ids[0]];
    var second = pointers[ids[1]];
    var mid = [(first.x + second.x) / 2, (first.y + second.y) / 2];
    var distance = Math.hypot(first.x - second.x, first.y - second.y) || 1;
    var rect = canvas.getBoundingClientRect();
    var next = Math.min(Math.max(drag.zoom * distance / drag.distance, mapZoomMin()), MAP_ZOOM_MAX);
    var ratio = drag.zoom / next;
    mapCenter = [
      drag.anchor[0] + (drag.center[0] - drag.anchor[0]) * ratio - (mid[0] - drag.mid[0]) * drag.view[2] / rect.width,
      drag.anchor[1] + (drag.center[1] - drag.anchor[1]) * ratio - (mid[1] - drag.mid[1]) * drag.view[3] / rect.height
    ];
    mapZoom = next;
  }

  box.addEventListener('pointerdown', function(event) {
    event.preventDefault();
    pointers[event.pointerId] = { x: event.clientX, y: event.clientY, from: [event.clientX, event.clientY] };
    box.setPointerCapture(event.pointerId);
    box.classList.add('grabbing');
    begin();
  });

  box.addEventListener('pointermove', function(event) {
    if (!pointers[event.pointerId] || !drag) {
      // 没在拖动时鼠标划过哪个落点就预览哪个落点的速率
      var hover = event.pointerType === 'mouse' ? hitGroup(event.clientX, event.clientY) : mapHover;
      if (hover !== mapHover) { mapHover = hover; renderMap(lastItems); }
      return;
    }
    pointers[event.pointerId] = {
      x: event.clientX, y: event.clientY, from: pointers[event.pointerId].from
    };
    if (Object.keys(pointers).length === 1) {
      var rect = canvas.getBoundingClientRect();
      mapCenter = [
        drag.center[0] - (event.clientX - drag.x) * drag.view[2] / rect.width,
        drag.center[1] - (event.clientY - drag.y) * drag.view[3] / rect.height
      ];
    } else {
      pinch();
    }
    renderMap(lastItems);
  });

  box.addEventListener('pointerleave', function() {
    if (drag || !mapHover) { return; }
    mapHover = null;
    renderMap(lastItems);
  });

  // 松开一指后按剩下的手指重建基准，几乎没有位移则视为单击选中
  function release(event) {
    var start = pointers[event.pointerId];
    delete pointers[event.pointerId];
    var tap = event.type === 'pointerup' && start && !Object.keys(pointers).length &&
      Math.hypot(event.clientX - start.from[0], event.clientY - start.from[1]) < 6;
    if (tap) {
      var hit = hitGroup(event.clientX, event.clientY);
      mapSelected = hit === mapSelected ? null : hit;
      renderMap(lastItems);
    }
    if (Object.keys(pointers).length) { begin(); } else { drag = null; box.classList.remove('grabbing'); }
  }
  box.addEventListener('pointerup', release);
  box.addEventListener('pointercancel', release);

  byId('zoom-in').addEventListener('click', function() { zoomMap(mapZoom * 1.4); });
  byId('zoom-out').addEventListener('click', function() { zoomMap(mapZoom / 1.4); });
  byId('zoom-reset').addEventListener('click', function() {
    mapZoom = mapZoomMin();
    mapCenter = [WORLD_MAP.width / 2, WORLD_MAP.height / 2];
    renderMap(lastItems);
  });
}

// 按端口大小列出各节点的当前速率，与标签首行的落点名称拼成多行文本
function labelLines(group) {
  return group.nodes.slice().sort(function(left, right) { return left.port - right.port; })
    .map(function(node) {
      var speed = (Number(node.upSpeed) || 0) + (Number(node.downSpeed) || 0);
      return node.port + '：' + formatBytes(speed) + '/s';
    });
}

// 落点挨得近时标签按上下左右逐步外移找空位，放不下时返回 false 宁可少画
function placeLabel(placed, label, x, y, radius, size, view) {
  var box = label.getBBox();
  var width = box.width;
  var height = box.height;
  var gap = radius + size * 0.4;
  var maxLeft = view[0] + view[2] - width;
  var maxTop = view[1] + view[3] - height;
  if (width > view[2] || height > view[3]) { return false; }

  for (var step = 0; step < 12; step++) {
    var shift = step * height * 0.8;
    var spots = [
      [x - width / 2, y + gap + step * height * 0.8],
      [x - width / 2, y - gap - height - step * height * 0.8],
      [x + gap + shift, y - height / 2],
      [x - gap - width - shift, y - height / 2],
    ];
    for (var which = 0; which < spots.length; which++) {
      var left = Math.min(Math.max(spots[which][0], view[0]), maxLeft);
      var top = Math.min(Math.max(spots[which][1], view[1]), maxTop);
      var clash = false;
      for (var index = 0; index < placed.length && !clash; index++) {
        var other = placed[index];
        if (top < other.bottom && other.top < top + height && left < other.right && other.left < left + width) {
          clash = true;
        }
      }
      if (!clash) {
        placed.push({ left: left, right: left + width, top: top, bottom: top + height });
        label.setAttribute('transform', 'translate(' + (left - box.x) + ',' + (top - box.y) + ')');
        return true;
      }
    }
  }
  return false;
}

// 把落点名称与各端口速率画成多行文本，首行以原点为中心居中排布
function labelText(lines, size) {
  var text = document.createElementNS(SVG_NS, 'text');
  text.setAttribute('class', 'label');
  text.setAttribute('font-size', size);
  text.setAttribute('stroke-width', size * 0.16);
  lines.forEach(function(line, index) {
    var tspan = document.createElementNS(SVG_NS, 'tspan');
    tspan.setAttribute('x', 0);
    tspan.setAttribute('y', index * size * 1.3);
    if (!index) { tspan.setAttribute('class', 'place'); }
    tspan.textContent = line;
    text.appendChild(tspan);
  });
  return text;
}

// 宽屏下按容器尺寸确定视野比例
function fitBox(box) {
  if (window.matchMedia('(max-width: 640px)').matches || !box.clientWidth) {
    mapAspect = MAP_RATIO;
    return;
  }
  var section = box.closest('section');
  var wrap = document.querySelector('.wrap');
  if (!section || !wrap) {
    mapAspect = MAP_RATIO;
    return;
  }

  // 除地图外其他区块都占固定高度，先算出它们占掉的纵向空间
  var others = 0;
  Array.prototype.forEach.call(wrap.children, function(child) {
    if (child === section || child.hidden) { return; }
    var style = getComputedStyle(child);
    others += child.getBoundingClientRect().height + (parseFloat(style.marginBottom) || 0);
  });
  var overhead = section.getBoundingClientRect().height - box.getBoundingClientRect().height;
  // 地图高度取窗口剩余空间，铺不下的方向靠视野裁切
  var height = Math.max(wrap.clientHeight - others - overhead, MAP_MIN_HEIGHT);
  mapAspect = Math.max(height / box.clientWidth, MAP_ASPECT_MIN);
}

// 生成以落点为中心、指定半径的圆
function markerCircle(point, radius, className) {
  var circle = document.createElementNS(SVG_NS, 'circle');
  circle.setAttribute('cx', point[0]);
  circle.setAttribute('cy', point[1]);
  circle.setAttribute('r', radius);
  circle.setAttribute('class', className);
  return circle;
}

// 生成一个落点标记，有速率的落点带扩散波纹
function buildMarker(entry, unit) {
  var point = entry.group.point;
  var radius = entry.radius;
  var busy = entry.summary.speed > 0;
  var marker = document.createElementNS(SVG_NS, 'g');
  marker.setAttribute('class', 'marker ' + entry.summary.state + (busy ? ' busy' : ''));
  marker.appendChild(markerCircle(point, radius * 1.5, 'halo'));

  // 每次重绘都重建标记，波纹用负延迟接着上一帧的相位继续扩散
  if (busy) {
    var phase = Date.now() % 2000;
    [0, 1000].forEach(function(offset) {
      var ripple = markerCircle(point, radius, 'ripple');
      ripple.style.strokeWidth = unit * 0.7;
      ripple.style.animationDelay = '-' + ((phase + offset) % 2000) + 'ms';
      marker.appendChild(ripple);
    });
  }

  var dot = markerCircle(point, radius, 'dot');
  dot.style.strokeWidth = unit * 0.9;
  marker.appendChild(dot);
  return marker;
}

// 重绘地图标记，底图只插入一次，后续只替换标记层
function renderMap(items) {
  if (byId('panel-map').hidden) { return; }
  var box = byId('map-canvas');
  if (!box.getAttribute('data-ready')) {
    box.innerHTML = WORLD_MAP.svg;
    box.setAttribute('data-ready', '1');
  }
  var svg = box.querySelector('svg');
  if (!svg) { return; }
  var layer = svg.querySelector('g.markers');
  if (!layer) {
    layer = document.createElementNS(SVG_NS, 'g');
    layer.setAttribute('class', 'markers');
    svg.appendChild(layer);
  }
  while (layer.firstChild) { layer.removeChild(layer.firstChild); }

  var grouped = groupByPlace(items);
  var keys = Object.keys(grouped.groups);
  keys.sort(function(left, right) {
    return grouped.groups[right].nodes.length - grouped.groups[left].nodes.length;
  });

  // 首次绘制放大到中国区域，之后视口由缩放与平移状态决定
  fitBox(box);
  if (!mapStarted) {
    mapStarted = true;
    var initial = chinaView();
    mapZoom = initial.zoom;
    mapCenter = initial.center;
  }
  var view = mapView();
  svg.setAttribute('viewBox', view.join(' '));
  setText(byId('zoom-reset'), Math.round(mapZoom / mapZoomMin() * 100) + '%');

  // 底图被缩小后标记也会跟着变小，按屏幕像素留出半径与字号的下限
  var unit = box.clientWidth > 0 ? view[2] / box.clientWidth : 1;
  var labelSize = unit * 11;
  var focus = mapHover || mapSelected;
  var focused = null;

  // 圆点先占位，标签避开圆点时不会压住其他落点
  var placed = [];
  mapGroups = keys.map(function(key) {
    var group = grouped.groups[key];
    var point = group.point;
    // 圆点按屏幕像素定大小，底图缩放时观感一致
    var radius = (4 + Math.sqrt(group.nodes.length) * 0.8) * unit;
    var entry = { key: key, group: group, radius: radius, summary: summarize(group), marker: null };
    if (key === focus) { focused = entry; }
    placed.push({
      left: point[0] - radius, right: point[0] + radius,
      top: point[1] - radius, bottom: point[1] + radius
    });
    entry.marker = buildMarker(entry, unit);
    layer.appendChild(entry.marker);
    return entry;
  });

  // 速率标签只画在悬停或选中的落点上，其余落点只留圆点
  if (focused) {
    var lines = [focused.key].concat(labelLines(focused.group));
    var label = labelText(lines, labelSize);
    focused.marker.appendChild(label);
    // 标签要先进 DOM 才量得到真实文本尺寸，放不下就整个去掉
    if (!placeLabel(placed, label, focused.group.point[0], focused.group.point[1], focused.radius, labelSize, view)) {
      focused.marker.removeChild(label);
    }
  }

  if (!items.length) {
    setText(byId('map-note'), '暂无节点接入');
  } else if (grouped.unknown > 0) {
    setText(byId('map-note'), keys.length + ' 个落点，' + grouped.unknown + ' 个节点无法定位');
  } else {
    setText(byId('map-note'), keys.length + ' 个落点');
  }
}

// 用一次推送的数据重绘汇总、列表与地图
function render(items) {
  lastItems = items;
  renderSummary(items);
  renderNodes(items);
  renderMap(items);
}

// 视图选择的本地存储键
var VIEW_STORAGE_KEY = 'tunnelexit_view';

// 读取上次的视图选择，本地存储不可用时回退到列表
function loadView() {
  try { return localStorage.getItem(VIEW_STORAGE_KEY) === 'map' ? 'map' : 'list'; }
  catch (error) { return 'list'; }
}

// 记住当前的视图选择
function saveView(view) {
  try { localStorage.setItem(VIEW_STORAGE_KEY, view); } catch (error) {}
}

// 在列表与地图之间切换，地图只在切过去时按当前容器尺寸重绘
function showPanel(name) {
  var map = name === 'map';
  byId('panel-map').hidden = !map;
  byId('panel-list').hidden = map;
  byId('tab-map').classList.toggle('active', map);
  byId('tab-list').classList.toggle('active', !map);
  saveView(map ? 'map' : 'list');
  if (map) { bindMap(); renderMap(lastItems); }
}

byId('tab-map').addEventListener('click', function() { showPanel('map'); });
byId('tab-list').addEventListener('click', function() { showPanel('list'); });

// 按上次的选择展示地图或列表
showPanel(loadView());

// 尺寸变化后按下一帧重绘地图，连续拖动时不会反复绘制
var resizePending = false;
window.addEventListener('resize', function() {
  if (resizePending) { return; }
  resizePending = true;
  window.requestAnimationFrame(function() {
    resizePending = false;
    if (!byId('panel-map').hidden) { renderMap(lastItems); }
  });
});

// 实时推送的节点数据，首帧全量，之后只推增量
var itemsByPort = new Map();

// 按状态与端口排序，与服务端的顺序一致
function sortItems() {
  return Array.from(itemsByPort.values()).sort(function(left, right) {
    var rank = stateRank(left.state) - stateRank(right.state);
    return rank !== 0 ? rank : left.port - right.port;
  });
}

var source = new EventSource(BASE + 'api/stream');
source.addEventListener('message', function(event) {
  var payload = null;
  try {
    payload = JSON.parse(event.data);
  } catch (error) {
    return;
  }
  if (!payload) { return; }
  // 全量帧清空本地缓存，增量帧只覆盖提到的节点
  if (payload.reset) { itemsByPort = new Map(); }
  var nodes = payload.nodes || [];
  var removed = payload.removed || [];
  // 没有变化的帧不必重绘
  if (!payload.reset && !nodes.length && !removed.length) { return; }
  nodes.forEach(function(node) { itemsByPort.set(node.port, node); });
  removed.forEach(function(port) { itemsByPort.delete(port); });
  render(sortItems());
  setText(byId('hint'), '数据每秒实时推送');
});
source.addEventListener('error', function() {
  setText(byId('hint'), '推送已断开，正在重连…');
});
