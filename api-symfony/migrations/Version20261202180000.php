<?php

declare(strict_types=1);

namespace DoctrineMigrations;

use Doctrine\DBAL\Platforms\PostgreSQLPlatform;
use Doctrine\DBAL\Schema\Schema;
use Doctrine\Migrations\AbstractMigration;

final class Version20261202180000 extends AbstractMigration
{
    public function getDescription(): string
    {
        return 'Erase device memory stored with likes (no longer collected)';
    }

    public function up(Schema $schema): void
    {
        $this->abortIf(
            !$this->connection->getDatabasePlatform() instanceof PostgreSQLPlatform,
            'This migration targets PostgreSQL only.',
        );

        $this->addSql('UPDATE posts_likes SET device_memory = NULL WHERE device_memory IS NOT NULL');
    }

    public function down(Schema $schema): void
    {
        // Erased values cannot be restored.
    }
}
