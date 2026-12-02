<?php

declare(strict_types=1);

namespace DoctrineMigrations;

use Doctrine\DBAL\Platforms\PostgreSQLPlatform;
use Doctrine\DBAL\Schema\Schema;
use Doctrine\Migrations\AbstractMigration;

final class Version20261202120000 extends AbstractMigration
{
    public function getDescription(): string
    {
        return 'Drop the unused contact messages (incomings) and newsletter subscriptions';
    }

    public function up(Schema $schema): void
    {
        $this->abortIf(
            !$this->connection->getDatabasePlatform() instanceof PostgreSQLPlatform,
            'This migration targets PostgreSQL only.',
        );

        $this->addSql("SET LOCAL lock_timeout = '1s'");
        $this->addSql('DROP TABLE IF EXISTS public.incomings, public.subscriptions');
    }

    public function down(Schema $schema): void
    {
        // The dropped tables held personal data and predate Doctrine migrations; restore them from a backup if ever needed.
    }
}
