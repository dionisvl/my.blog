<?php

declare(strict_types=1);

namespace DoctrineMigrations;

use Doctrine\DBAL\Platforms\PostgreSQLPlatform;
use Doctrine\DBAL\Schema\Schema;
use Doctrine\Migrations\AbstractMigration;
use Doctrine\Migrations\Exception\IrreversibleMigration;

final class Version20261201120000 extends AbstractMigration
{
    public function getDescription(): string
    {
        return 'Drop the unused shop (orders, products) and Laravel leftovers (telescope, password_resets, visitor, post_visitor, migrations)';
    }

    public function up(Schema $schema): void
    {
        $this->abortIf(
            !$this->connection->getDatabasePlatform() instanceof PostgreSQLPlatform,
            'This migration targets PostgreSQL only.',
        );

        $this->addSql("SET LOCAL lock_timeout = '1s'");
        $this->addSql('DROP TABLE IF EXISTS public.orders, public.products, public.telescope_entries_tags, public.telescope_entries, public.telescope_monitoring, public.password_resets, public.post_visitor, public.visitor, public.migrations');
    }

    public function down(Schema $schema): void
    {
        throw new IrreversibleMigration('Dropped legacy tables are restored from a backup, not by a migration.');
    }
}
