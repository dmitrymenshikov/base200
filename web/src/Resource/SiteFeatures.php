<?php

declare(strict_types=1);

namespace App\Resource;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;

/**
 * Catalogue and persistence of per-site nginx features. The core stores every
 * feature as a named map entry; a form only posts the features it owns, so
 * saving one page must keep the rest and the stored settings intact.
 */
final class SiteFeatures
{
    /** The eleven features accepted by PUT /api/v1/sites/{id}/features. */
    public const NAMES = [
        'gzip' => 'Gzip', 'brotli' => 'Brotli', 'cache' => 'Кэш',
        'hotlink' => 'Защита от горячих ссылок', 'error_pages' => 'Страницы ошибок',
        'ip_whitelist' => 'Разрешённые IP', 'ip_blacklist' => 'Запрещённые IP',
        'rate_limit' => 'Ограничение частоты', 'basic_auth' => 'Basic Auth',
        'redirect' => 'Перенаправления', 'maintenance' => 'Режим обслуживания',
    ];

    /** Short explanations shown on the feature pages. */
    public const DESCRIPTIONS = [
        'gzip' => 'Сжимает HTML, CSS, JS и JSON перед отправкой браузеру: страницы открываются быстрее и расходуют меньше трафика. Чем выше уровень сжатия, тем меньше файл, но больше нагрузка на CPU. Настройка min_length задаёт минимальный размер ответа в байтах, который стоит сжимать.',
        'brotli' => 'Более современный алгоритм сжатия (от Google): обычно даёт файлы меньше, чем gzip. Требует модуля ngx_brotli в nginx и поддержки браузером; браузеры используют Brotli в основном по HTTPS. Если модуль не установлен, применение конфигурации завершится ошибкой.',
        'cache' => 'Выставляет заголовок Expires: браузер и промежуточные кэши хранят статику указанное время и не запрашивают её заново. Примеры значений: 1h, 1d, 7d, 30d, 1y.',
        'hotlink' => 'Защита от горячих ссылок: если запрос приходит с чужого домена, nginx возвращает 403. Здесь перечислены домены, которым можно брать файлы сайта; none — запросы вообще без заголовка Referer.',
        'error_pages' => 'Включает собственные страницы ошибок: 404 → /404.html, ошибки 5xx → /50x.html из каталога сайта. Без этой опции nginx всё равно возвращает правильные коды 404/500, но показывает встроенную страницу nginx, а не вашу.',
        'ip_whitelist' => 'Пускает на сайт только перечисленные IP-адреса и подсети, всем остальным возвращает 403. Удобно закрыть сайт или админку от внешнего доступа.',
        'ip_blacklist' => 'Запрещает перечисленным IP-адресам и подсетям доступ к сайту; остальные адреса работают как обычно.',
        'rate_limit' => 'Ограничивает частоту запросов с одного IP: не более 10 запросов в секунду плюс заданный burst. Защищает от наплыва запросов и простых DDoS-атак.',
        'basic_auth' => 'Включает HTTP Basic Auth: пока не введёте логин и пароль, сайт не откроется. Данные хранятся в htpasswd; пароль нигде не показывается — оставьте поле пустым, чтобы не менять сохранённый.',
        'redirect' => 'На все запросы сайта возвращает код перенаправления и адрес назначения. 301/308 — постоянный переход, 302/307 — временный. Для точечных правил используйте раздел «Перенаправления».',
        'maintenance' => 'Временно закрывает сайт: на все запросы возвращается 503 Service Unavailable. Используйте во время обновлений, чтобы посетители видели заглушку вместо недостроенного сайта.',
    ];

    /**
     * Settings keys/defaults mirror internal/sites/render.go::featureSnippet
     * so values map 1:1 to the generated nginx directives.
     */
    public const SETTINGS = [
        'gzip' => [
            'level' => ['label' => 'Уровень сжатия (1–9)', 'default' => '6', 'type' => 'number', 'min' => 1, 'max' => 9],
            'min_length' => ['label' => 'Минимальный размер ответа, байт', 'default' => '256', 'type' => 'number', 'min' => 0, 'max' => 1000000],
        ],
        'brotli' => [
            'quality' => ['label' => 'Качество сжатия (1–11)', 'default' => '6', 'type' => 'number', 'min' => 1, 'max' => 11],
        ],
        'cache' => [
            'expires' => ['label' => 'Срок кэширования', 'default' => '1d', 'placeholder' => '1d, 2h, 30m'],
        ],
        'hotlink' => [
            'domains' => ['label' => 'Разрешённые домены', 'default' => 'localhost', 'placeholder' => 'example.com www.example.com'],
        ],
        'error_pages' => [
            'not_found' => ['label' => 'Страница 404', 'default' => '/404.html', 'placeholder' => '/404.html'],
            'server_error' => ['label' => 'Страница 5xx', 'default' => '/50x.html', 'placeholder' => '/50x.html'],
        ],
        'ip_whitelist' => [
            'list' => ['label' => 'Разрешённые IP (через запятую)', 'default' => '127.0.0.1', 'placeholder' => '127.0.0.1, 10.0.0.0/8'],
        ],
        'ip_blacklist' => [
            'list' => ['label' => 'Запрещённые IP (через запятую)', 'default' => '', 'placeholder' => '10.0.0.5'],
        ],
        'rate_limit' => [
            'burst' => ['label' => 'Burst запросов', 'default' => '10', 'type' => 'number', 'min' => 1, 'max' => 1000],
        ],
        'basic_auth' => [
            'user' => ['label' => 'Пользователь', 'default' => '', 'placeholder' => 'Имя пользователя'],
            'password' => ['label' => 'Пароль', 'default' => '', 'type' => 'password', 'placeholder' => 'Оставьте пустым, чтобы не менять'],
        ],
        'redirect' => [
            'code' => ['label' => 'Код ответа', 'default' => '301', 'type' => 'select',
                'options' => ['301' => '301 — постоянно', '302' => '302 — временно', '307' => '307 — временно', '308' => '308 — постоянно']],
            'url' => ['label' => 'Адрес назначения', 'default' => '/', 'placeholder' => '/'],
        ],
    ];

    public function __construct(private readonly CoreApi $core)
    {
    }

    /**
     * @return array{state: array<string, bool>, settings: array<string, array<string, string>>}
     */
    public function load(int $siteId, ?string $token = null): array
    {
        $state = [];
        $settings = [];
        try {
            $rows = $this->core->request('GET', '/api/v1/sites/'.$siteId.'/features', null, $token);
        } catch (CoreApiException) {
            return ['state' => $state, 'settings' => $settings];
        }
        foreach ($rows as $row) {
            if (!\is_array($row) || !isset($row['feature'])) {
                continue;
            }
            $name = (string) $row['feature'];
            $state[$name] = !empty($row['enabled']);
            $settings[$name] = \is_array($row['settings'] ?? null) ? $row['settings'] : [];
        }

        return ['state' => $state, 'settings' => $settings];
    }

    /**
     * @param array<string, mixed> $posted features posted by this form only
     * @param array<string, mixed> $postedSettings settings posted by this form only
     */
    public function save(int $siteId, ?string $token, array $posted, array $postedSettings): void
    {
        $stored = $this->load($siteId, $token)['settings'];
        $features = [];
        foreach (array_keys(self::NAMES) as $name) {
            if (!\array_key_exists($name, $posted)) {
                continue;
            }
            $value = $posted[$name];
            $enabled = \is_bool($value)
                ? $value
                : \in_array((string) $value, ['1', 'true', 'on'], true);
            $settings = $stored[$name] ?? [];
            unset($settings['enabled']);
            $sent = \is_array($postedSettings[$name] ?? null) ? $postedSettings[$name] : [];
            foreach (self::SETTINGS[$name] ?? [] as $field => $spec) {
                if (!\array_key_exists($field, $sent)) {
                    // Preserve the stored value (or fall back to its default).
                    if (!isset($settings[$field]) || '' === (string) $settings[$field]) {
                        $settings[$field] = (string) ($spec['default'] ?? '');
                    }
                    continue;
                }
                // An empty password field means "leave the stored password".
                if ('password' === ($spec['type'] ?? '') && (null === $sent[$field] || '' === (string) $sent[$field])) {
                    continue;
                }
                $settings[$field] = null === $sent[$field]
                    ? (string) ($spec['default'] ?? '')
                    : (string) $sent[$field];
            }
            $features[$name] = ['enabled' => $enabled ? '1' : '0'] + $settings;
        }
        if ([] === $features) {
            return;
        }
        $this->core->request('PUT', '/api/v1/sites/'.$siteId.'/features', ['features' => $features], $token);
    }
}
