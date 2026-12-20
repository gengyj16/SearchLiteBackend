export function escapeHtml(str) {
  return String(str ?? "")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;");
}

export function renderSubmitPage({
  name = "",
  url = "",
  autoApprove = true,
  requirePassword = false,
} = {}) {
  const escapedName = escapeHtml(String(name ?? "").trim());
  const escapedUrl = escapeHtml(String(url ?? "").trim());
  const approvalNote = autoApprove
    ? "提交后立即生效。"
    : "提交后需管理员审核通过。";
  const passwordFieldHtml = requirePassword
    ? `
      <label for="server-password">访问密码</label>
      <input id="server-password" name="serverPassword" type="password" required autocomplete="current-password" placeholder="请输入服务端访问密码" />
      <div class="hint">当前后端已开启访问密码保护，提交时通过请求头验证。</div>`
    : "";

  return `<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>提交自定义搜索引擎 - SearchLite</title>
  <style>
    :root {
      color-scheme: light dark;
      --bg: #f6f8fa;
      --card: #ffffff;
      --fg: #1f2328;
      --muted: #656d76;
      --border: #d0d7de;
      --accent: #0969da;
      --accent-hover: #0550ae;
      --ok-bg: #dafbe1;
      --ok-fg: #116329;
      --err-bg: #ffebe9;
      --err-fg: #cf222e;
    }
    @media (prefers-color-scheme: dark) {
      :root {
        --bg: #0d1117;
        --card: #161b22;
        --fg: #e6edf3;
        --muted: #8b949e;
        --border: #30363d;
        --accent: #2f81f7;
        --accent-hover: #58a6ff;
        --ok-bg: #12261e;
        --ok-fg: #3fb950;
        --err-bg: #2c1517;
        --err-fg: #f85149;
      }
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      padding: 24px 16px;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "PingFang SC", "Microsoft YaHei", sans-serif;
      background: var(--bg);
      color: var(--fg);
      line-height: 1.5;
    }
    .card {
      max-width: 520px;
      margin: 0 auto;
      background: var(--card);
      border: 1px solid var(--border);
      border-radius: 12px;
      padding: 24px;
      box-shadow: 0 2px 10px rgba(0, 0, 0, 0.06);
    }
    h1 { font-size: 20px; margin: 0 0 8px; }
    .sub { font-size: 13px; color: var(--muted); margin: 0 0 20px; }
    label { display: block; font-size: 14px; font-weight: 600; margin: 14px 0 6px; }
    input[type="text"], input[type="url"], input[type="password"] {
      width: 100%;
      padding: 10px 12px;
      font-size: 15px;
      border: 1px solid var(--border);
      border-radius: 8px;
      background: transparent;
      color: var(--fg);
    }
    .hint { font-size: 12px; color: var(--muted); margin-top: 4px; }
    button {
      margin-top: 20px;
      width: 100%;
      padding: 11px 16px;
      font-size: 15px;
      font-weight: 600;
      border: none;
      border-radius: 8px;
      background: var(--accent);
      color: #fff;
      cursor: pointer;
    }
    button:hover { background: var(--accent-hover); }
    button:disabled { opacity: 0.6; cursor: not-allowed; }
    .discover-row { display: flex; gap: 8px; align-items: stretch; }
    .discover-row input { flex: 1; }
    .btn-secondary {
      margin-top: 0;
      width: auto;
      white-space: nowrap;
      padding: 10px 14px;
      font-size: 14px;
      background: transparent;
      color: var(--accent);
      border: 1px solid var(--border);
    }
    .btn-secondary:hover { background: var(--bg); }
    .msg {
      display: none;
      margin-top: 16px;
      padding: 10px 12px;
      border-radius: 8px;
      font-size: 14px;
    }
    .msg.ok { display: block; background: var(--ok-bg); color: var(--ok-fg); }
    .msg.err { display: block; background: var(--err-bg); color: var(--err-fg); }
  </style>
</head>
<body>
  <main class="card">
    <h1>提交搜索引擎</h1>
    <p class="sub">
      将自定义搜索引擎分享到自托管的搜索 Lite 引擎库。${approvalNote}
    </p>
    <form id="submit-form" method="post" action="/api/v1/search-providers">
      <label for="discover-input">自动探测站内搜索（可选）</label>
      <div class="discover-row">
        <input id="discover-input" type="text" maxlength="128" placeholder="输入网站域名或名称，如 archlinux.org / GitLab" />
        <button id="discover-btn" type="button" class="btn-secondary">探测</button>
      </div>
      <div class="hint">自动解析网站 OpenSearch / Schema.org SearchAction / 搜索表单并填充下方字段。</div>

      <label for="name">引擎名称</label>
      <input id="name" name="name" type="text" required maxlength="64" placeholder="例如：知乎" value="${escapedName}" />

      <label for="url">搜索 URL（使用 %s 表示关键词）</label>
      <input id="url" name="url" type="url" required maxlength="1024" placeholder="https://www.zhihu.com/search?type=content&amp;q=%s" value="${escapedUrl}" />
      <div class="hint">必须以 http:// 或 https:// 开头，且包含 %s 占位符。</div>

      <label for="aliases">拼音或别名（可选，空格分隔）</label>
      <input id="aliases" name="aliases" type="text" maxlength="256" placeholder="例如：zhihu zh" />${passwordFieldHtml}

      <button id="submit-btn" type="submit">提交</button>
    </form>
    <div id="status" class="msg" role="status"></div>
  </main>
  <script>
    (function () {
      var form = document.getElementById('submit-form');
      var btn = document.getElementById('submit-btn');
      var discoverBtn = document.getElementById('discover-btn');
      var discoverInput = document.getElementById('discover-input');
      var statusEl = document.getElementById('status');
      var passwordInput = document.getElementById('server-password');

      function show(ok, text) {
        statusEl.className = 'msg ' + (ok ? 'ok' : 'err');
        statusEl.textContent = text;
      }

      if (discoverBtn && discoverInput) {
        discoverBtn.addEventListener('click', function () {
          var q = discoverInput.value.trim();
          if (!q) {
            show(false, '请输入要探测的网站域名或关键词');
            discoverInput.focus();
            return;
          }
          var headers = { 'Accept': 'application/json' };
          if (passwordInput) {
            var pw = passwordInput.value.trim();
            if (!pw) {
              show(false, '请先填写访问密码');
              passwordInput.focus();
              return;
            }
            headers['X-Server-Password'] = pw;
          }
          discoverBtn.disabled = true;
          show(true, '正在自动探测站内搜索...');
          fetch('/api/v1/search-providers/discover?key=' + encodeURIComponent(q), { headers: headers })
            .then(function (resp) {
              return resp.json().catch(function () { return {}; }).then(function (data) {
                return { ok: resp.ok, status: resp.status, data: data };
              });
            })
            .then(function (res) {
              if (res.status === 401) {
                show(false, '访问密码错误或未填写');
                if (passwordInput) passwordInput.focus();
                return;
              }
              if (!res.ok) {
                show(false, (res.data && res.data.error) ? ('探测失败：' + res.data.error) : ('探测失败 (HTTP ' + res.status + ')'));
                return;
              }
              var list = (res.data && res.data.providers) || [];
              if (list.length === 0) {
                show(false, '未自动探测到该站点的站内搜索模板，请手动填写。');
                return;
              }
              var first = list[0];
              if (first.name) document.getElementById('name').value = first.name;
              if (first.url) document.getElementById('url').value = first.url;
              show(true, '已自动探测到站内搜索（方式：' + (first.source || 'auto') + '），确认无误后点击提交。');
            })
            .catch(function (err) {
              show(false, '网络错误：' + err.message);
            })
            .finally(function () {
              discoverBtn.disabled = false;
            });
        });
      }

      form.addEventListener('submit', function (e) {
        e.preventDefault();
        var headers = { 'Content-Type': 'application/json', 'Accept': 'application/json' };
        if (passwordInput) {
          var pw = passwordInput.value.trim();
          if (!pw) {
            show(false, '访问密码错误或未填写');
            passwordInput.focus();
            return;
          }
          headers['X-Server-Password'] = pw;
        }
        btn.disabled = true;
        show(true, '正在提交...');
        var payload = {
          name: document.getElementById('name').value.trim(),
          url: document.getElementById('url').value.trim(),
          aliases: document.getElementById('aliases').value.trim()
        };
        fetch('/api/v1/search-providers', {
          method: 'POST',
          headers: headers,
          body: JSON.stringify(payload)
        })
          .then(function (resp) {
            return resp.json().catch(function () { return {}; }).then(function (data) {
              return { ok: resp.ok, status: resp.status, data: data };
            });
          })
          .then(function (res) {
            if (res.ok) {
              if (res.data.status === 'pending') {
                show(true, '提交成功，等待管理员审核。');
              } else {
                show(true, '提交成功，已收录到搜索引擎库！');
              }
            } else if (res.status === 401) {
              show(false, '访问密码错误或未填写');
              if (passwordInput) passwordInput.focus();
            } else {
              show(false, (res.data && res.data.error) ? ('提交失败：' + res.data.error) : ('提交失败 (HTTP ' + res.status + ')'));
            }
          })
          .catch(function (err) {
            show(false, '网络错误：' + err.message);
          })
          .finally(function () {
            btn.disabled = false;
          });
      });
    })();
  </script>
</body>
</html>
`;
}
