-- 관리기 전용 DB에서 별도로 검토·적용할 스키마입니다. 프로그램은 자동 실행하지 않습니다.
CREATE TABLE volume_backup_manager.backup_leadership (
    singleton_id TINYINT UNSIGNED NOT NULL,
    generation BIGINT NOT NULL,
    owner VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    revision BIGINT UNSIGNED NOT NULL,
    PRIMARY KEY (singleton_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 새 전용 DB 최초 적용용이며 기존 세대 기록에 덮어쓰지 않습니다.
INSERT INTO volume_backup_manager.backup_leadership
    (singleton_id, generation, owner, revision) VALUES (1, 0, '', 0);

CREATE TABLE volume_backup_manager.backup_target_versions (
    target_name VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    config_version BIGINT UNSIGNED NOT NULL,
    config_json LONGTEXT NOT NULL,
    PRIMARY KEY (target_name, config_version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE volume_backup_manager.backup_jobs (
    job_id VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    target_name VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    config_version BIGINT UNSIGNED NOT NULL,
    request_key VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    active_target VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NULL,
    job_state VARCHAR(32) NOT NULL,
    revision BIGINT UNSIGNED NOT NULL,
    job_json LONGTEXT NOT NULL,
    updated_at_us BIGINT NOT NULL,
    PRIMARY KEY (job_id),
    UNIQUE KEY request_once (request_key),
    UNIQUE KEY one_unresolved_target (active_target),
    KEY target_jobs (target_name, job_id),
    CONSTRAINT backup_job_config FOREIGN KEY (target_name, config_version)
      REFERENCES volume_backup_manager.backup_target_versions(target_name, config_version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE volume_backup_manager.backup_records (
    backup_id VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    job_id VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    target_name VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    volume_id VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    data_time_us BIGINT NOT NULL,
    revision BIGINT UNSIGNED NOT NULL,
    record_json LONGTEXT NOT NULL,
    updated_at_us BIGINT NOT NULL,
    PRIMARY KEY (backup_id),
    KEY target_records (target_name, backup_id),
    CONSTRAINT backup_record_job FOREIGN KEY (job_id) REFERENCES volume_backup_manager.backup_jobs(job_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE volume_backup_manager.backup_job_events (
    event_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    job_id VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    event_kind VARCHAR(32) NOT NULL,
    created_at_us BIGINT NOT NULL,
    PRIMARY KEY (event_id),
    KEY job_events (job_id, created_at_us),
    CONSTRAINT backup_event_job FOREIGN KEY (job_id) REFERENCES volume_backup_manager.backup_jobs(job_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
