<?php
// Base200 default start page. Replace this file with your application.
$base200Host = $_SERVER['HTTP_HOST'] ?? 'localhost';
$base200Host = is_string($base200Host) ? $base200Host : 'localhost';
?>
<!doctype html>
<html lang="ru">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title><?= htmlspecialchars($base200Host, ENT_QUOTES, 'UTF-8') ?> — сайт готов</title>
  <style>
    :root { color-scheme: light dark; }
    * { box-sizing: border-box; }
    body {
      margin: 0; min-height: 100vh; display: grid; place-items: center; padding: 24px;
      font: 15px/1.6 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      background: #0a0b0d; color: #f4f6f8;
    }
    main { width: min(560px, 100%); padding: 32px; border: 1px solid #262b33; border-radius: 16px; background: #121417; }
    .brand { font-weight: 800; letter-spacing: .1em; color: #b8f24a; }
    h1 { margin: 24px 0 8px; font-size: 28px; letter-spacing: -.02em; }
    p { margin: 0 0 12px; color: #b9c0ca; }
    code { padding: 2px 6px; border-radius: 6px; background: #1d2127; color: #f4f6f8; }
    .host { color: #f4f6f8; font-weight: 600; }
  </style>
</head>
<body>
  <main>
    <div class="brand">BASE200</div>
    <h1>Сайт готов</h1>
    <p><span class="host"><?= htmlspecialchars($base200Host, ENT_QUOTES, 'UTF-8') ?></span> уже отвечает через веб-сервер.</p>
    <p>Это стартовая страница по умолчанию. Замените <code>public/<?= htmlspecialchars(basename(__FILE__), ENT_QUOTES, 'UTF-8') ?></code> файлами вашего приложения.</p>
  </main>
</body>
</html>
