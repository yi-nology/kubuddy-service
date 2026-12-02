INSERT INTO kb_u_user ( id, username, full_name, email, password, password_expiry_date, user_expiry_date, status ) 
SELECT "00000000001", "admin", "系统管理员", "", "$2a$10$RaZvDg8M4T8.MpUN4YCmPeuDE2bW9fwp7pjWqm5y8OvRIDeJizsaq", CURDATE() + INTERVAL 4 DAY, "2099-12-31", "enabled" 
FROM DUAL WHERE NOT EXISTS (SELECT id FROM kb_u_user WHERE id = "00000000001");

REPLACE INTO kb_u_group (id,name,description,status) VALUES
	 ('00000000001','administrators','系统内置管理员，可以管理 Kuboard 中所有内容','enabled');

REPLACE INTO kb_u_role (id,name,description,scope_type,role_rules) VALUES
	 ('00000000001','admin-kuboard',' 管理 Kuboard 层级的资源对象','kuboard','{"rules":[{"apiGroup":"*","resource":"*","verbs":["list","get","create","update","delete"]}]}'),
	 ('00000000002','admin-cluster',' 管理 Kubernetes 集群层级的资源对象','cluster','{"rules":[{"apiGroup":"*","resource":"*","verbs":["get","list","create","update","delete"]}]}'),
	 ('00000000003','admin-namespace',' 管理 Kubernetes 名称空间层级的资源对象','namespace','{"rules":[{"apiGroup":"*","resource":"*","verbs":["get","list","create","update","delete"]}]}'),
   ('00000000004','viewer-kuboard',' 管理 Kuboard 层级的资源对象','kuboard','{"rules":[{"apiGroup":"*","resource":"*","verbs":["list","get"]}]}'),
	 ('00000000005','viewer-cluster',' 管理 Kubernetes 集群层级的资源对象','cluster','{"rules":[{"apiGroup":"*","resource":"*","verbs":["get","list"]}]}'),
	 ('00000000006','viewer-namespace',' 管理 Kubernetes 名称空间层级的资源对象','namespace','{"rules":[{"apiGroup":"*","resource":"*","verbs":["get","list"]}]}');

REPLACE INTO kb_u_group_role (id,kb_group_id,kb_role_id,scope_cluster,scope_namespace) VALUES
	 ('00000000001','00000000001','00000000001','',''),
	 ('00000000002','00000000001','00000000002','*',''),
	 ('00000000003','00000000001','00000000003','*','*');

REPLACE INTO kb_u_user_group (id,kb_user_id,kb_group_id,status,expiry_date) VALUES
	 ('00000000001','00000000001','00000000001','enabled','2099-12-31');
