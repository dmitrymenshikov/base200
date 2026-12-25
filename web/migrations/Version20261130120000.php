<?php

declare(strict_types=1);

namespace DoctrineMigrations;

use Doctrine\DBAL\Schema\Schema;
use Doctrine\Migrations\AbstractMigration;

/** Per-user memory of the dashboard attention items already acknowledged. */
final class Version20261130120000 extends AbstractMigration
{
    public function getDescription(): string
    {
        return 'Remember dismissed dashboard attention items per panel user';
    }

    public function up(Schema $schema): void
    {
        $this->addSql('ALTER TABLE panel_user_settings ADD COLUMN dashboard_attention_dismissed_at DATETIME DEFAULT NULL');
        $this->addSql("ALTER TABLE panel_user_settings ADD COLUMN dashboard_attention_seen TEXT NOT NULL DEFAULT '[]'");
    }

    public function down(Schema $schema): void
    {
        // The previous migration drops panel_user_settings entirely.
    }
}
