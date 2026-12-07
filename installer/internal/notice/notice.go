// Package notice shows an error to a user who started a program by double
// click, where no console would show it.
package notice

// Error shows message with title in a native dialog where one is available;
// it returns once the user has closed it. Output on standard error is the
// last resort.
func Error(title, message string) {
	show(title, message)
}
