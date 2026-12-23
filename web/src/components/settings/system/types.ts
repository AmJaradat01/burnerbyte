/** Result of the admin "Test connection" calls for SMTP and object storage. */
export interface SmtpTestResult {
  success: boolean;
  message: string;
  response_time?: string;
}
