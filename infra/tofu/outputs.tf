output "namespaces" {
  description = "Created project namespaces."
  value       = sort([for ns in kubernetes_namespace_v1.project : ns.metadata[0].name])
}

output "argocd_namespace" {
  description = "Namespace where Argo CD is installed."
  value       = helm_release.argocd.namespace
}
