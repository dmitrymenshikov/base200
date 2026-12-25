<?php

declare(strict_types=1);

namespace DoctrineMigrations;

use Doctrine\DBAL\Schema\Schema;
use Doctrine\Migrations\AbstractMigration;

/** Panel-local state: sessions, legacy inert columns, UI settings and login audit. */
final class Version20261124000000 extends AbstractMigration
{
    public function getDescription(): string
    {
        return 'Create panel.db state (sessions, settings, login audit)';
    }

    public function up(Schema $schema): void
    {
        $this->addSql('CREATE TABLE IF NOT EXISTS panel_user_settings (
            username VARCHAR(128) NOT NULL PRIMARY KEY,
            two_factor_secret VARCHAR(128) DEFAULT NULL,
            two_factor_enabled BOOLEAN NOT NULL DEFAULT 0,
            theme VARCHAR(16) NOT NULL DEFAULT "dark",
            locale VARCHAR(8) NOT NULL DEFAULT "ru",
            updated_at DATETIME NOT NULL
        )');
        $this->addSql('CREATE TABLE IF NOT EXISTS panel_login_audit (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            username VARCHAR(128) NOT NULL,
            event VARCHAR(64) NOT NULL,
            ip VARCHAR(64) NOT NULL,
            created_at DATETIME NOT NULL
        )');
        $this->addSql('CREATE INDEX IF NOT EXISTS idx_panel_login_created ON panel_login_audit (created_at)');
        $this->addSql('CREATE TABLE IF NOT EXISTS panel_sessions (
            sess_id VARCHAR(128) NOT NULL PRIMARY KEY,
            sess_data BLOB NOT NULL,
            sess_lifetime INTEGER NOT NULL,
            sess_time INTEGER NOT NULL
        )');
        $this->addSql('CREATE INDEX IF NOT EXISTS idx_panel_sessions_time ON panel_sessions (sess_time)');
    }

    public function down(Schema $schema): void
    {
        $this->addSql('DROP TABLE IF EXISTS panel_sessions');
        $this->addSql('DROP TABLE IF EXISTS panel_login_audit');
        $this->addSql('DROP TABLE IF EXISTS panel_user_settings');
    }
}
